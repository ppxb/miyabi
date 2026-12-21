package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/settings"
)

const (
	// maxJavdbBackfillPages bounds the JavDB supplementary walk when the source
	// keeps advertising more pages, such as repeated empty pages.
	maxJavdbBackfillPages = 200
	// backfillRetryDelay keeps a failed page out of the one-minute queue.
	backfillRetryDelay = 30 * time.Minute
)

// Backfill imports one page of a followed actor's back catalogue per call.
// The FANZA catalogue is read from the persisted actor filmography shared with
// the actor page, so it is not fetched from upstream a second time; JavDB
// public actor pages fill works FANZA does not list. The worker runs separately
// from the daily check so the import stays low priority: each run records at
// most one page, and updated_at advances on every handled page so the queue
// rotates between actors. A failed page advances no offset and is retried on
// the next tick; rotation keeps one failing actor from blocking the others.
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
	works, err := service.filmography(ctx, record.TargetID, record.FanzaID, time.Time{})
	if err != nil {
		service.deferBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s page %d: %w", subscriptionLabel(record), page, err)
	}
	start := page * actorFeedPageSize
	end := min(len(works), start+actorFeedPageSize)
	var movies []domain.Movie
	if start < end {
		movies = works[start:end]
	}
	return service.recordBackfillPage(ctx, record, movies, "fanza", end < len(works))
}

func (service *Service) backfillJavdb(ctx context.Context, record *ent.Subscription) error {
	if record.JavdbID == "" || record.JavdbBackfillDone {
		return nil
	}
	if record.FanzaID == "" && record.BackfillDone {
		// The old single-source worker already walked this actor's JavDB
		// catalogue; carry that progress over instead of scraping it again.
		if err := record.Update().SetJavdbBackfillDone(true).ClearBackfillRetryAt().Exec(ctx); err != nil && !ent.IsNotFound(err) {
			service.deferBackfill(ctx, record)
			return fmt.Errorf("carry JavDB backfill progress for actor %s: %w", subscriptionLabel(record), err)
		}
		return nil
	}
	page := record.JavdbBackfillPage + 1
	if page > maxJavdbBackfillPages {
		slog.WarnContext(ctx, "JavDB actor backfill reached the page limit", "actor", subscriptionLabel(record), "target", record.TargetID, "page", record.JavdbBackfillPage)
		update := record.Update().
			Where(subscription.StatusEQ(subscription.StatusActive), subscription.JavdbIDEQ(record.JavdbID), subscription.JavdbBackfillPageEQ(record.JavdbBackfillPage)).
			SetJavdbBackfillDone(true).ClearBackfillRetryAt()
		if err := update.Exec(ctx); err != nil {
			service.deferBackfill(ctx, record)
			return fmt.Errorf("finish JavDB backfill for actor %s: %w", subscriptionLabel(record), err)
		}
		return nil
	}
	movies, hasMore, err := service.discover.ActorWorksPage(ctx, record.JavdbID, page)
	if err != nil {
		service.deferBackfill(ctx, record)
		return fmt.Errorf("backfill JavDB actor %s page %d: %w", subscriptionLabel(record), page, err)
	}
	if len(movies) == 0 && hasMore {
		// Do not end the catalogue on a page the parser could not import:
		// advance to the next page and let the walk finish naturally.
		slog.WarnContext(ctx, "JavDB actor page had no importable works; continuing", "actor", subscriptionLabel(record), "page", page)
	}
	return service.recordBackfillPage(ctx, record, movies, "javdb", hasMore)
}

func (service *Service) recordBackfillPage(ctx context.Context, record *ent.Subscription, movies []domain.Movie, source string, hasMore bool) error {
	cfg, err := settings.LoadSubscription(ctx, service.database)
	if err != nil {
		service.deferBackfill(ctx, record)
		return fmt.Errorf("load subscription settings: %w", err)
	}
	autoOrigin := ""
	if cfg.AutoDownload.Mode == settings.AutoDownloadAll {
		autoOrigin = string(subscription.AutoDownloadOriginCatalogue)
	}
	changed := false
	err = ent.WithTx(ctx, service.database, func(tx *ent.Tx) error {
		// A subscription may have been removed or advanced while fetching the page.
		update := tx.Subscription.UpdateOneID(record.ID).Where(subscription.StatusEQ(subscription.StatusActive)).
			ClearBackfillRetryAt()
		if source == "fanza" {
			update.Where(subscription.FanzaIDEQ(record.FanzaID), subscription.BackfillPageEQ(record.BackfillPage)).
				SetBackfillPage(record.BackfillPage + 1).SetBackfillDone(!hasMore)
		} else {
			update.Where(subscription.JavdbIDEQ(record.JavdbID), subscription.JavdbBackfillPageEQ(record.JavdbBackfillPage)).
				SetJavdbBackfillPage(record.JavdbBackfillPage + 1).SetJavdbBackfillDone(!hasMore)
		}
		if err := update.Exec(ctx); ent.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if len(movies) == 0 {
			return nil
		}
		changed = true
		return importBackfillWorks(ctx, tx, record.ID, movies, source, autoOrigin)
	})
	if err != nil {
		service.deferBackfill(ctx, record)
		return fmt.Errorf("backfill actor %s: %w", subscriptionLabel(record), err)
	}
	if changed {
		service.tasks.NotifyMonitorChanged()
	}
	return nil
}

// Fetch both identities in one query. A legacy row can have a source ID but
// no normalized work key. A shared work still needs this actor's catalogue link.
func importBackfillWorks(ctx context.Context, tx *ent.Tx, actorID int, movies []domain.Movie, source, autoOrigin string) error {
	keys := make([]string, len(movies))
	targets := make([]string, len(movies))
	preferred := make(map[string]int, len(movies))
	for i, movie := range movies {
		keys[i], targets[i] = codeid.Normalize(movie.Code), movie.ID
		// A source may repeat its ID, sometimes with the code missing.
		if previous, ok := preferred[movie.ID]; !ok || keys[previous] == "" && keys[i] != "" {
			preferred[movie.ID] = i
		}
	}
	byKey, byTarget, err := loadMovieRows(ctx, tx.Subscription, keys, targets)
	if err != nil {
		return err
	}
	var creates []*ent.SubscriptionCreate
	var links []*ent.ActorWorkCreate
	seen := make(map[string]bool, len(movies))
	for i, movie := range movies {
		if preferred[movie.ID] != i {
			continue
		}
		key := keys[i]
		indexKey := key
		if indexKey == "" {
			indexKey = movie.ID
		}
		if seen[indexKey] {
			continue
		}
		seen[indexKey] = true
		links = append(links, tx.ActorWork.Create().SetActorSubscriptionID(actorID).SetMovieTargetID(indexKey))
		existing := byKey[key]
		if existing == nil {
			existing = byTarget[movie.ID]
		}
		summary := domain.MovieSummary{ID: movie.ID, Code: movie.Code, Title: movie.Title, Cover: movie.Cover, ReleaseDate: movie.ReleaseDate}
		if existing == nil {
			creates = append(creates, movieCreate(tx.Subscription, summary, key, AddMovieOptions{
				OriginID: &actorID, Source: source, AutoDownloadOrigin: autoOrigin}))
		} else if source == "fanza" && key != "" && existing.Source != "fanza" {
			target := byTarget[movie.ID]
			if err := updateFanzaFields(existing, summary, target != nil && target.ID != existing.ID).Exec(ctx); err != nil {
				return err
			}
		}
	}
	if len(creates) > 0 {
		if err := tx.Subscription.CreateBulk(creates...).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.ActorWork.CreateBulk(links...).OnConflictColumns(actorwork.FieldActorSubscriptionID, actorwork.FieldMovieTargetID).DoNothing().Exec(ctx)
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
	now := time.Now()
	record, err := service.database.Subscription.Query().
		Where(
			subscription.KindEQ(subscription.KindActor),
			subscription.StatusEQ(subscription.StatusActive),
			subscription.ChecksGT(0),
			subscription.Or(subscription.BackfillRetryAtIsNil(), subscription.BackfillRetryAtLTE(now)),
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

// deferBackfill refreshes updated_at so the rotation moves past this row and
// keeps it out of the queue until the cooldown expires. A missing row is fine:
// it was removed while being handled.
func (service *Service) deferBackfill(ctx context.Context, record *ent.Subscription) {
	now := time.Now()
	_ = record.Update().SetUpdatedAt(now).SetBackfillRetryAt(now.Add(backfillRetryDelay)).Exec(ctx)
}
