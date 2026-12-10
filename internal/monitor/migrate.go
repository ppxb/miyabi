package monitor

import (
	"context"
	"fmt"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

const workKeyMigrationSetting = "subscription.work_key_migrated"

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
		// Prefer the row whose target id is not the code itself: that is the
		// JavDB listing, whose id the detail view can use directly.
		if !prefersKeep(row, key) || prefersKeep(keeper, key) {
			if err := tx.Subscription.DeleteOneID(row.ID).Exec(ctx); err != nil {
				return err
			}
			continue
		}
		if err := tx.Subscription.DeleteOneID(keeper.ID).Exec(ctx); err != nil {
			return err
		}
		keepers[key] = row
	}
	for key, row := range keepers {
		if row.WorkKey != nil && *row.WorkKey == key {
			continue
		}
		if err := tx.Subscription.UpdateOneID(row.ID).SetWorkKey(key).Exec(ctx); err != nil {
			return err
		}
	}
	return service.migrateActorWorkKeys(ctx, tx, workKeyOf)
}

func prefersKeep(row *ent.Subscription, key string) bool {
	return codeid.Normalize(row.TargetID) != key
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
