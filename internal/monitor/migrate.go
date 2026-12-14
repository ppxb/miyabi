package monitor

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

const workKeyMigrationSetting = "subscription.work_key_source_migrated"

// MigrateWorkKeys backfills the cross-source work key on movie subscriptions,
// folds duplicate rows for the same work, and remaps the catalogue index onto
// the same key. It runs once per database before the workers start; the marker
// is written in the same transaction, so an interrupted migration is retried
// on the next start and a committed one is never replayed.
func (service *Service) MigrateWorkKeys(ctx context.Context) error {
	migrated, found, err := database.LoadSetting[bool](ctx, service.database, workKeyMigrationSetting)
	if err != nil {
		return err
	}
	if found && migrated {
		return nil
	}
	if err := ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
		if err := service.migrateWorkKeys(ctx, tx); err != nil {
			return err
		}
		return database.SaveSetting(ctx, tx.Client(), workKeyMigrationSetting, true)
	}); err != nil {
		return fmt.Errorf("migrate subscription work keys: %w", err)
	}
	return nil
}

func (service *Service) migrateWorkKeys(ctx context.Context, tx *ent.Tx) error {
	rows, err := tx.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).
		Order(ent.Asc(subscription.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	workKeyOf := make(map[string]string, len(rows))
	keepers := make(map[string]*ent.Subscription)
	var folded []*ent.Subscription
	for _, row := range rows {
		key := codeid.Normalize(row.Code)
		if key == "" && row.WorkKey != nil {
			key = *row.WorkKey
		}
		if key == "" {
			continue
		}
		workKeyOf[row.TargetID] = key
		keeper := keepers[key]
		if keeper == nil {
			keepers[key] = row
			continue
		}
		if migratedSource(row, key) == "fanza" && migratedSource(keeper, key) != "fanza" {
			keeper, row = row, keeper
			keepers[key] = keeper
		}
		merged, err := keeper.Update().
			SetNillableOriginID(cmp.Or(keeper.OriginID, row.OriginID)).
			SetTitle(cmp.Or(keeper.Title, row.Title)).
			SetCover(cmp.Or(keeper.Cover, row.Cover)).
			SetReleaseDate(cmp.Or(keeper.ReleaseDate, row.ReleaseDate)).Save(ctx)
		if err != nil {
			return err
		}
		keepers[key] = merged
		folded = append(folded, row)
		if err := tx.Subscription.DeleteOneID(row.ID).Exec(ctx); err != nil {
			return err
		}
	}
	for key, row := range keepers {
		source := migratedSource(row, key)
		if row.WorkKey != nil && *row.WorkKey == key && row.Source == source {
			continue
		}
		if err := tx.Subscription.UpdateOneID(row.ID).SetWorkKey(key).SetSource(source).Exec(ctx); err != nil {
			return err
		}
	}
	if err := service.migrateActorWorkKeys(ctx, tx, workKeyOf); err != nil {
		return err
	}
	writer := Service{database: tx.Client()}
	for _, row := range folded {
		if row.OriginID != nil {
			if err := writer.recordActorWork(ctx, *row.OriginID, workKeyOf[row.TargetID]); err != nil {
				return err
			}
		}
	}
	return migrateActorCursors(ctx, tx, workKeyOf)
}

func migrateActorCursors(ctx context.Context, tx *ent.Tx, workKeyOf map[string]string) error {
	actors, err := tx.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.CursorNEQ("")).
		Select(subscription.FieldID, subscription.FieldCursor).All(ctx)
	if err != nil {
		return err
	}
	for _, actor := range actors {
		cursor, err := decodeCursor(actor.Cursor)
		if err != nil {
			return fmt.Errorf("decode subscription %d cursor: %w", actor.ID, err)
		}
		changed := false
		for index, target := range cursor.SeenMovieIDs {
			if key, ok := workKeyOf[target]; ok && key != target {
				cursor.SeenMovieIDs[index] = key
				changed = true
			}
		}
		if changed {
			if err := actor.Update().SetCursor(cursor.encode()).Exec(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func migratedSource(row *ent.Subscription, key string) string {
	if row.Source != "" {
		return row.Source
	}
	if codeid.Normalize(row.TargetID) == key {
		return "fanza"
	}
	prefix, number, ok := strings.Cut(key, "-")
	if ok && prefix != "" && number != "" && strings.Trim(number, "0123456789") == "" {
		cid := strings.TrimLeft(strings.ToUpper(row.TargetID), "0123456789")
		if serial, found := strings.CutPrefix(cid, prefix); found && serial != "" &&
			strings.TrimLeft(serial, "0") == strings.TrimLeft(number, "0") {
			return "fanza"
		}
	}
	return "javdb"
}

func (service *Service) migrateActorWorkKeys(ctx context.Context, tx *ent.Tx, workKeyOf map[string]string) error {
	rows, err := tx.ActorWork.Query().Order(ent.Asc(actorwork.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	type update struct {
		id  int
		key string
	}
	keep := make([]update, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		key := row.MovieTargetID
		if mapped, ok := workKeyOf[key]; ok {
			key = mapped
		}
		pair := fmt.Sprintf("%d\x00%s", row.ActorSubscriptionID, key)
		if seen[pair] {
			// Delete duplicates before any key update, so shifting one row
			// onto another's key cannot hit the unique index.
			if err := tx.ActorWork.DeleteOneID(row.ID).Exec(ctx); err != nil {
				return err
			}
			continue
		}
		seen[pair] = true
		if key != row.MovieTargetID {
			keep = append(keep, update{id: row.ID, key: key})
		}
	}
	// Park every changed key on a temporary unique value first: a final key can
	// still be held by another row that moves later, which would trip the
	// unique index mid-migration.
	for _, row := range keep {
		if err := tx.ActorWork.UpdateOneID(row.id).
			SetMovieTargetID(fmt.Sprintf("migrate:%d", row.id)).Exec(ctx); err != nil {
			return err
		}
	}
	for _, row := range keep {
		if err := tx.ActorWork.UpdateOneID(row.id).SetMovieTargetID(row.key).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
