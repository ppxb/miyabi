package monitor

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/settings"
)

const subscriptionBatchSize = 500

type AddMovieOptions struct {
	// OriginID marks a subscription spawned by an actor subscription.
	OriginID *int
	// Source is the listing that produced the work. FANZA data replaces a
	// JavDB row for the same work; JavDB never overwrites FANZA data.
	Source string
	// AutoDownloadOrigin queues a newly created movie subscription for
	// automatic download. Empty means no automatic download.
	AutoDownloadOrigin string
}

// addMovie records a new work found by an actor check. Movies are never
// subscribed directly; an existing subscription is left untouched unless the
// new listing comes from FANZA and the stored row came from JavDB. Works are
// deduplicated by their normalized catalogue number, so FANZA and JavDB
// listings of the same work share one row.
func (service *Service) addMovie(ctx context.Context, summary domain.MovieSummary, opts AddMovieOptions) (Item, error) {
	workKey := codeid.Normalize(summary.Code)
	existing, found, err := service.existingMovie(ctx, summary.ID, workKey)
	if err != nil {
		return Item{}, err
	}
	if found {
		if opts.Source == "fanza" && workKey != "" && existing.Source != "fanza" {
			return service.applyFanzaData(ctx, existing, summary, workKey)
		}
		return subscriptionItem(existing), nil
	}
	return service.createMovie(ctx, summary, opts)
}

func loadMovieRows(ctx context.Context, client *ent.SubscriptionClient, keys, targets []string) (map[string]*ent.Subscription, map[string]*ent.Subscription, error) {
	rows, err := client.Query().Where(subscription.KindEQ(subscription.KindMovie),
		subscription.Or(subscription.WorkKeyIn(keys...), subscription.TargetIDIn(targets...))).
		Select(subscription.FieldID, subscription.FieldWorkKey, subscription.FieldTargetID, subscription.FieldSource).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]*ent.Subscription, len(rows))
	byTarget := make(map[string]*ent.Subscription, len(rows))
	for _, row := range rows {
		if row.WorkKey != nil && *row.WorkKey != "" {
			byKey[*row.WorkKey] = row
		}
		byTarget[row.TargetID] = row
	}
	return byKey, byTarget, nil
}

func (service *Service) applyFanzaData(ctx context.Context, existing *ent.Subscription, summary domain.MovieSummary, workKey string) (Item, error) {
	// A very old row may still hold the FANZA target id without a work key;
	// keep its id in that case rather than failing the unique index.
	targetTaken, err := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie), subscription.TargetIDEQ(summary.ID), subscription.IDNEQ(existing.ID)).
		Exist(ctx)
	if err != nil {
		return Item{}, fmt.Errorf("check FANZA target id for work %s: %w", workKey, err)
	}
	updated, err := updateFanzaFields(existing, summary, targetTaken).Save(ctx)
	if err != nil {
		return Item{}, fmt.Errorf("prefer FANZA data for work %s: %w", workKey, err)
	}
	return subscriptionItem(updated), nil
}

func updateFanzaFields(existing *ent.Subscription, summary domain.MovieSummary, targetTaken bool) *ent.SubscriptionUpdateOne {
	// Prefer FANZA's fields but never replace known data with an empty value.
	update := existing.Update().SetSource("fanza")
	if existing.WorkKey == nil || *existing.WorkKey == "" {
		update.SetWorkKey(codeid.Normalize(summary.Code))
	}
	if summary.Code != "" {
		update = update.SetCode(summary.Code)
	}
	if summary.Title != "" {
		update = update.SetTitle(summary.Title)
	}
	if summary.Cover != "" {
		update = update.SetCover(summary.Cover)
	}
	if summary.ReleaseDate != "" {
		update = update.SetReleaseDate(summary.ReleaseDate)
	}
	if !targetTaken && summary.ID != "" {
		update = update.SetTargetID(summary.ID)
	}
	return update
}

func movieCreate(client *ent.SubscriptionClient, summary domain.MovieSummary, workKey string, opts AddMovieOptions) *ent.SubscriptionCreate {
	create := client.Create().
		SetKind(subscription.KindMovie).SetTargetID(summary.ID).SetCode(summary.Code).
		SetTitle(summary.Title).SetCover(summary.Cover).SetReleaseDate(summary.ReleaseDate).
		SetSource(opts.Source).SetNillableOriginID(opts.OriginID)
	if workKey != "" {
		create.SetWorkKey(workKey)
	}
	if opts.AutoDownloadOrigin != "" {
		create.SetAutoDownloadState(subscription.AutoDownloadStatePending).
			SetAutoDownloadOrigin(subscription.AutoDownloadOrigin(opts.AutoDownloadOrigin)).
			SetAutoDownloadNextAt(download.InitialAttempt(summary.ReleaseDate, time.Now()))
	}
	return create
}

func (service *Service) createMovie(ctx context.Context, summary domain.MovieSummary, opts AddMovieOptions) (Item, error) {
	workKey := codeid.Normalize(summary.Code)
	record, err := movieCreate(service.database.Subscription, summary, workKey, opts).Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			// Lost a race with a concurrent add; query the existing row once.
			if existing, found, findErr := service.existingMovie(ctx, summary.ID, workKey); findErr == nil && found {
				return subscriptionItem(existing), nil
			}
		}
		return Item{}, fmt.Errorf("create movie subscription: %w", err)
	}
	// Actor checks publish the entire result after their transaction commits.
	if opts.OriginID == nil {
		service.tasks.NotifyMonitorChanged()
	}
	return subscriptionItem(record), nil
}

// existingMovie finds the subscription already recorded for a work. The work
// key is the cross-source identity; a missing key, or a key that no row holds
// yet, falls back to the source id so rows migrated without a key are reused.
func (service *Service) existingMovie(ctx context.Context, movieID, workKey string) (*ent.Subscription, bool, error) {
	if workKey != "" {
		existing, err := service.database.Subscription.Query().
			Where(subscription.KindEQ(subscription.KindMovie), subscription.WorkKeyEQ(workKey)).
			Only(ctx)
		if err == nil {
			return existing, true, nil
		}
		if !ent.IsNotFound(err) {
			return nil, false, fmt.Errorf("find subscription: %w", err)
		}
	}
	existing, err := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie), subscription.TargetIDEQ(movieID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("find subscription: %w", err)
	}
	return existing, true, nil
}

type UpdateOptions struct {
	// Status pauses or resumes an actor subscription.
	Status *string
}

func (service *Service) Update(ctx context.Context, id int, opts UpdateOptions) (Item, error) {
	record, err := service.database.Subscription.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if opts.Status == nil {
		return subscriptionItem(record), nil
	}
	status := subscription.Status(*opts.Status)
	if record.Kind != subscription.KindActor || (status != subscription.StatusActive && status != subscription.StatusPaused) {
		return Item{}, domain.E(domain.KindInvalid, "只有演员订阅可以暂停或恢复", nil)
	}
	update := record.Update().SetStatus(status)
	if status == subscription.StatusActive {
		cfg, err := settings.LoadSubscription(ctx, service.database)
		if err != nil {
			return Item{}, fmt.Errorf("load subscription settings: %w", err)
		}
		next := nextDaily(time.Now(), cfg.CheckTime)
		cursor, err := decodeCursor(record.Cursor)
		if err != nil {
			return Item{}, fmt.Errorf("decode subscription %d cursor: %w", id, err)
		}
		if !cursor.Initialized {
			// Paused before its first check: the baseline is still due now.
			next = time.Now()
		}
		update.SetNextCheckAt(next).ClearError()
	}
	updated, err := update.Save(ctx)
	if err != nil {
		return Item{}, fmt.Errorf("update subscription %d: %w", id, err)
	}
	service.tasks.NotifySubscriptionsChanged()
	return subscriptionItem(updated), nil
}

// Remove deletes a subscription; a missing ID surfaces as not found. A work is
// recorded once under the first actor that found it, so each work of a removed
// actor moves to another followed actor whose cursor saw it or whose catalogue
// index lists it, or is deleted.
func (service *Service) Remove(ctx context.Context, id int) error {
	if err := ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
		works, err := tx.Subscription.Query().Where(subscription.OriginIDEQ(id)).
			Select(subscription.FieldID, subscription.FieldWorkKey, subscription.FieldTargetID).All(ctx)
		if err != nil {
			return err
		}
		if len(works) > 0 {
			others, err := tx.Subscription.Query().
				Where(subscription.KindEQ(subscription.KindActor), subscription.IDNEQ(id)).
				Select(subscription.FieldID, subscription.FieldCursor).All(ctx)
			if err != nil {
				return err
			}
			cursorSeenBy := make(map[string]int)
			owners := make(map[int]bool, len(others))
			for _, other := range others {
				owners[other.ID] = true
				cursor, err := decodeCursor(other.Cursor)
				if err != nil {
					return fmt.Errorf("decode subscription %d cursor: %w", other.ID, err)
				}
				for _, movieID := range cursor.SeenMovieIDs {
					cursorSeenBy[movieID] = other.ID
				}
			}
			// The catalogue index knows which actors list each work, so it
			// covers backfilled works and both sources. Works with a normalized
			// code are keyed by it; rows migrated before the key existed, and
			// works without a code, keep the source id.
			indexKey := func(work *ent.Subscription) string {
				if work.WorkKey != nil && *work.WorkKey != "" {
					return *work.WorkKey
				}
				return work.TargetID
			}
			var workKeys []string
			seenKey := make(map[string]bool, len(works))
			for _, work := range works {
				key := indexKey(work)
				if key != "" && !seenKey[key] {
					seenKey[key] = true
					workKeys = append(workKeys, key)
				}
			}
			indexedByKey := make(map[string]int)
			for keys := range slices.Chunk(workKeys, subscriptionBatchSize) {
				indexed, err := tx.ActorWork.Query().
					Where(actorwork.ActorSubscriptionIDNEQ(id), actorwork.MovieTargetIDIn(keys...)).
					Select(actorwork.FieldActorSubscriptionID, actorwork.FieldMovieTargetID).All(ctx)
				if err != nil {
					return fmt.Errorf("query actor work owners: %w", err)
				}
				for _, row := range indexed {
					if owners[row.ActorSubscriptionID] {
						indexedByKey[row.MovieTargetID] = row.ActorSubscriptionID
					}
				}
			}
			transfers := make(map[int][]int)
			for _, work := range works {
				owner, ok := indexedByKey[indexKey(work)]
				if !ok {
					// Older rows may predate the catalogue index; their cursor
					// entries still identify another actor that saw the work.
					owner, ok = cursorSeenBy[indexKey(work)]
				}
				if !ok {
					owner, ok = cursorSeenBy[work.TargetID]
				}
				if ok {
					transfers[owner] = append(transfers[owner], work.ID)
				}
			}
			for owner, ids := range transfers {
				for batch := range slices.Chunk(ids, subscriptionBatchSize) {
					if err := tx.Subscription.Update().Where(subscription.IDIn(batch...)).SetOriginID(owner).Exec(ctx); err != nil {
						return err
					}
				}
			}
			// The remaining rows have no other owner.
			if _, err := tx.Subscription.Delete().Where(subscription.OriginIDEQ(id)).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.ActorWork.Delete().Where(actorwork.ActorSubscriptionID(id)).Exec(ctx); err != nil {
			return err
		}
		return tx.Subscription.DeleteOneID(id).Exec(ctx)
	}); err != nil {
		return err
	}
	service.tasks.NotifySubscriptionsChanged()
	return nil
}
