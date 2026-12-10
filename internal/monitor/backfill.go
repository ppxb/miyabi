package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

// Backfill imports one page of a followed actor's back catalogue per call.
// FANZA is imported first; once it is complete, the JavDB public actor pages
// fill works FANZA does not list. The worker runs separately from the daily
// check so the import stays low priority: each run records at most one page,
// and updated_at advances on every handled page so the queue rotates between
// actors. A failed page advances no offset and is retried on the next tick;
// rotation keeps one failing actor from blocking the others.
func (service *Service) Backfill(ctx context.Context) error {
	record, err := service.nextBackfill(ctx)
	if err != nil || record == nil {
		return err
	}
	if record.FanzaID != "" && !record.BackfillDone {
		return service.backfillFanza(ctx, record)
	}
	return service.backfillJavdb(ctx, record)
}

func (service *Service) backfillFanza(ctx context.Context, record *ent.Subscription) error {
	page := record.BackfillPage
	movies, hasMore, err := service.fanza.ActressWorksPage(ctx, record.FanzaID, page*actorFeedPageSize)
	if err != nil {
		service.touchBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s page %d: %w", record.Title, page, err)
	}
	update := record.Update().SetBackfillPage(page + 1)
	if !hasMore {
		update.SetBackfillDone(true)
	}
	if err := service.recordBackfillPage(ctx, record, update, movies, "fanza"); err != nil {
		return err
	}
	return nil
}

func (service *Service) backfillJavdb(ctx context.Context, record *ent.Subscription) error {
	if record.JavdbID == "" || record.JavdbBackfillDone {
		return nil
	}
	if record.FanzaID == "" && record.BackfillDone {
		// The old single-source worker already walked this actor's JavDB
		// catalogue; carry that progress over instead of scraping it again.
		if err := record.Update().SetJavdbBackfillDone(true).Exec(ctx); err != nil && !ent.IsNotFound(err) {
			return fmt.Errorf("carry JavDB backfill progress for actor %s: %w", record.Title, err)
		}
		return nil
	}
	page := record.JavdbBackfillPage + 1
	movies, hasMore, err := service.discover.ActorWorksPage(ctx, record.JavdbID, page)
	if err != nil {
		service.touchBackfill(ctx, record)
		return fmt.Errorf("backfill JavDB actor %s page %d: %w", record.Title, page, err)
	}
	if len(movies) == 0 && hasMore {
		// Do not end the catalogue on a page the parser could not import:
		// advance to the next page and let the walk finish naturally.
		slog.WarnContext(ctx, "JavDB actor page had no importable works; continuing", "actor", record.Title, "page", page)
	}
	update := record.Update().SetJavdbBackfillPage(page)
	if !hasMore {
		update.SetJavdbBackfillDone(true)
	}
	if err := service.recordBackfillPage(ctx, record, update, movies, "javdb"); err != nil {
		return err
	}
	return nil
}

func (service *Service) recordBackfillPage(ctx context.Context, record *ent.Subscription, update *ent.SubscriptionUpdateOne, movies []domain.Movie, source string) error {
	var spawnErrors []error
	for _, movie := range movies {
		if err := service.spawnMovie(ctx, record, movie, source); err != nil {
			spawnErrors = append(spawnErrors, err)
		}
	}
	if len(spawnErrors) > 0 {
		// Keep the page so failed works are retried, but rotate the queue.
		service.touchBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s: %w", record.Title, errors.Join(spawnErrors...))
	}
	if err := update.Exec(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("save backfill progress for actor %s: %w", record.Title, err)
	}
	return nil
}

// nextBackfill picks the least recently handled subscription still importing.
// A subscription needs a resolved source and a finished first check, because
// that check fixes the source; backfilling before it could mix FANZA and
// JavDB ids for the same work. JavDB rows are only queued while its optional
// account is logged in.
func (service *Service) nextBackfill(ctx context.Context) (*ent.Subscription, error) {
	fanzaPending := subscription.And(subscription.FanzaIDNEQ(""), subscription.BackfillDoneEQ(false))
	pending := fanzaPending
	if service.actorIDResolver != nil && service.actorIDResolver.JavdbAvailable(ctx) {
		pending = subscription.Or(pending, subscription.And(subscription.JavdbIDNEQ(""), subscription.JavdbBackfillDoneEQ(false)))
	}
	record, err := service.database.Subscription.Query().
		Where(
			subscription.KindEQ(subscription.KindActor),
			subscription.StatusEQ(subscription.StatusActive),
			subscription.ChecksGT(0),
			pending,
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

// touchBackfill refreshes updated_at so the rotation moves past this row.
// A missing row is fine: it was removed while being handled.
func (service *Service) touchBackfill(ctx context.Context, record *ent.Subscription) {
	_ = record.Update().SetUpdatedAt(time.Now()).Exec(ctx)
}
