package monitor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

// Backfill imports one page of a followed actor's back catalogue per call.
// The worker runs separately from the daily check so the import stays low
// priority: each run records at most one page, and updated_at advances on
// every handled page so the queue rotates between actors. A failed page
// advances no offset and is retried on the next tick; rotation keeps one
// failing actor from blocking the others.
func (service *Service) Backfill(ctx context.Context) error {
	record, err := service.nextBackfill(ctx)
	if err != nil || record == nil {
		return err
	}
	page := record.BackfillPage
	movies, hasMore, err := service.backfillWorks(ctx, record, page)
	if err != nil {
		// Rotate a failing subscription to the tail so one unreachable actor
		// cannot stall the queue while it is retried.
		service.touchBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s page %d: %w", record.Title, page, err)
	}
	var spawnErrors []error
	for _, movie := range movies {
		if err := service.spawnMovie(ctx, record, movie); err != nil {
			spawnErrors = append(spawnErrors, err)
		}
	}
	if len(spawnErrors) > 0 {
		// Keep the page so failed works are retried, but rotate the queue.
		service.touchBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s page %d: %w", record.Title, page, errors.Join(spawnErrors...))
	}
	update := record.Update().SetBackfillPage(page + 1)
	if !hasMore {
		update.SetBackfillDone(true)
	}
	if err := update.Exec(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("save backfill progress for actor %s: %w", record.Title, err)
	}
	return nil
}

// nextBackfill picks the least recently handled subscription still importing.
// A subscription needs a resolved source and a finished first check, because
// that check fixes the source; backfilling before it could mix FANZA and
// JavDB ids for the same work.
func (service *Service) nextBackfill(ctx context.Context) (*ent.Subscription, error) {
	record, err := service.database.Subscription.Query().
		Where(
			subscription.KindEQ(subscription.KindActor),
			subscription.StatusEQ(subscription.StatusActive),
			subscription.BackfillDoneEQ(false),
			subscription.ChecksGT(0),
			subscription.Or(subscription.FanzaIDNEQ(""), subscription.JavdbIDNEQ("")),
		).
		Order(ent.Asc(subscription.FieldUpdatedAt), ent.Asc(subscription.FieldID)).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load next actor backfill: %w", err)
	}
	return record, nil
}

// backfillWorks lists one source page for an actor, newest first. Both sources
// page by release date, so a work inserted upstream while the import runs can
// shift across a page boundary and be skipped; the import accepts that rare
// miss rather than overlapping pages.
func (service *Service) backfillWorks(ctx context.Context, record *ent.Subscription, page int) ([]domain.Movie, bool, error) {
	if record.FanzaID != "" {
		// The offset is in actorFeedPageSize units, which must stay equal to
		// the provider's page size.
		movies, hasMore, err := service.fanza.ActressWorksPage(ctx, record.FanzaID, page*actorFeedPageSize)
		if err != nil {
			return nil, false, fmt.Errorf("list FANZA actress %s works: %w", record.FanzaID, err)
		}
		return movies, hasMore, nil
	}
	movies, err := service.discover.BrowseMovies(ctx, domain.BrowseOptions{
		EntityType: domain.EntityActor, EntityID: record.JavdbID,
		Sort: "release", Order: "desc", Page: page + 1, Limit: actorFeedPageSize,
	})
	if err != nil {
		return nil, false, fmt.Errorf("browse JavDB actor %s works: %w", record.JavdbID, err)
	}
	return movies, len(movies) == actorFeedPageSize, nil
}

// touchBackfill refreshes updated_at so the rotation moves past this row.
// A missing row is fine: it was removed while being handled.
func (service *Service) touchBackfill(ctx context.Context, record *ent.Subscription) {
	_ = record.Update().SetUpdatedAt(time.Now()).Exec(ctx)
}
