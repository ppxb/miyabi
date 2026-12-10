package monitor

import (
	"context"
	"fmt"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

type AddMovieOptions struct {
	// OriginID marks a subscription spawned by an actor subscription.
	OriginID *int
}

// addMovie records a new work found by an actor check. Movies are never
// subscribed directly; an existing subscription is left untouched. Works are
// deduplicated by their normalized catalogue number, so FANZA and JavDB
// listings of the same work share one row.
func (service *Service) addMovie(ctx context.Context, summary domain.MovieSummary, opts AddMovieOptions) (Item, error) {
	workKey := codeid.Normalize(summary.Code)
	if item, found, err := service.existingMovie(ctx, summary.ID, workKey); err != nil || found {
		return item, err
	}
	return service.createMovie(ctx, summary, opts)
}

func (service *Service) createMovie(ctx context.Context, summary domain.MovieSummary, opts AddMovieOptions) (Item, error) {
	workKey := codeid.Normalize(summary.Code)
	create := service.database.Subscription.Create().
		SetKind(subscription.KindMovie).SetTargetID(summary.ID).SetCode(summary.Code).
		SetTitle(summary.Title).SetCover(summary.Cover).SetReleaseDate(summary.ReleaseDate).
		SetNillableOriginID(opts.OriginID)
	if workKey != "" {
		create.SetWorkKey(workKey)
	}
	record, err := create.Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			// Lost a race with a concurrent add; query the existing row once.
			if item, found, findErr := service.existingMovie(ctx, summary.ID, workKey); findErr == nil && found {
				return item, nil
			}
		}
		return Item{}, fmt.Errorf("create movie subscription: %w", err)
	}
	service.tasks.NotifyMonitorChanged()
	return subscriptionItem(record), nil
}

// existingMovie finds the subscription already recorded for a work. The work
// key is the cross-source identity; a missing key, or a key that no row holds
// yet, falls back to the source id so rows migrated without a key are reused.
func (service *Service) existingMovie(ctx context.Context, movieID, workKey string) (Item, bool, error) {
	if workKey != "" {
		existing, err := service.database.Subscription.Query().
			Where(subscription.KindEQ(subscription.KindMovie), subscription.WorkKeyEQ(workKey)).
			Only(ctx)
		if err == nil {
			return subscriptionItem(existing), true, nil
		}
		if !ent.IsNotFound(err) {
			return Item{}, false, fmt.Errorf("find subscription: %w", err)
		}
	}
	existing, err := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie), subscription.TargetIDEQ(movieID)).Only(ctx)
	if ent.IsNotFound(err) {
		return Item{}, false, nil
	}
	if err != nil {
		return Item{}, false, fmt.Errorf("find subscription: %w", err)
	}
	return subscriptionItem(existing), true, nil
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
	update := record.Update()
	if opts.Status != nil {
		status := subscription.Status(*opts.Status)
		if record.Kind != subscription.KindActor || (status != subscription.StatusActive && status != subscription.StatusPaused) {
			return Item{}, domain.E(domain.KindInvalid, "只有演员订阅可以暂停或恢复", nil)
		}
		update.SetStatus(status)
		if status == subscription.StatusActive {
			next := nextDaily(time.Now(), service.config(ctx).CheckTime)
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
		works, err := tx.Subscription.Query().Where(subscription.OriginIDEQ(id)).All(ctx)
		if err != nil {
			return err
		}
		if len(works) > 0 {
			others, err := tx.Subscription.Query().
				Where(subscription.KindEQ(subscription.KindActor), subscription.IDNEQ(id)).All(ctx)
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
			if len(workKeys) > 0 {
				indexed, err := tx.ActorWork.Query().
					Where(actorwork.ActorSubscriptionIDNEQ(id), actorwork.MovieTargetIDIn(workKeys...)).
					All(ctx)
				if err != nil {
					return fmt.Errorf("query actor work owners: %w", err)
				}
				for _, row := range indexed {
					if owners[row.ActorSubscriptionID] {
						indexedByKey[row.MovieTargetID] = row.ActorSubscriptionID
					}
				}
			}
			for _, work := range works {
				owner, ok := indexedByKey[indexKey(work)]
				if !ok {
					// Older rows may predate the catalogue index; their cursor
					// entries still identify another actor that saw the work.
					owner, ok = cursorSeenBy[work.TargetID]
				}
				if ok {
					err = tx.Subscription.UpdateOneID(work.ID).SetOriginID(owner).Exec(ctx)
				} else {
					err = tx.Subscription.DeleteOneID(work.ID).Exec(ctx)
				}
				if err != nil {
					return err
				}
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
