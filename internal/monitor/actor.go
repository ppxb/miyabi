package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

func (service *Service) existingActor(ctx context.Context, actorID string) (Item, bool, error) {
	existing, err := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ(actorID)).Only(ctx)
	if ent.IsNotFound(err) {
		return Item{}, false, nil
	}
	if err != nil {
		return Item{}, false, fmt.Errorf("find actor subscription: %w", err)
	}
	if existing.Status != subscription.StatusPaused {
		return subscriptionItem(existing), true, nil
	}
	item, err := service.Update(ctx, existing.ID, UpdateOptions{Status: new(string(subscription.StatusActive))})
	return item, true, err
}

// AddActor follows a library actor by key. The subscription is recorded and
// scheduled for the next background monitor run: resolving the actor's
// FANZA/JavDB ids and taking the first works baseline happen on that check, so
// following never waits on an upstream query. Re-adding a paused subscription
// resumes it.
func (service *Service) AddActor(ctx context.Context, actorKey string) (Item, error) {
	identity, err := service.actors(ctx, actorKey)
	if err != nil {
		return Item{}, err
	}
	// Subscriptions are stored under the canonical key, whatever spelling came in.
	actorKey = identity.Key
	if item, found, err := service.existingActor(ctx, actorKey); err != nil || found {
		return item, err
	}
	record, err := service.database.Subscription.Create().
		SetKind(subscription.KindActor).SetTargetID(actorKey).SetTitle(identity.Name).SetCover(identity.Avatar).
		SetFanzaID(identity.FanzaID).SetJavdbID(identity.JavdbID).SetStatus(subscription.StatusActive).
		SetNextCheckAt(time.Now()).Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			if item, found, findErr := service.existingActor(ctx, actorKey); findErr == nil && found {
				return item, nil
			}
		}
		return Item{}, fmt.Errorf("create actor subscription: %w", err)
	}
	service.tasks.NotifySubscriptionsChanged()
	return subscriptionItem(record), nil
}

// actorWorks merges the actor's persisted filmography with JavDB pages, with
// FANZA priority, and treats one successful source as a successful check. The
// filmography is the catalogue the actor page already shows, so FANZA works are
// not fetched a second time. JavDB is skipped unless its optional account is
// logged in.
func (service *Service) actorWorks(ctx context.Context, record *ent.Subscription, fanzaID, javdbID string, since time.Time) ([]domain.Movie, error) {
	if fanzaID == "" && javdbID == "" {
		return nil, domain.E(domain.KindInvalid, "没有可用的影片来源", nil)
	}
	var fanzaMovies, javdbMovies []domain.Movie
	var errs []error
	sources, successes := 0, 0
	if fanzaID != "" {
		sources++
		movies, err := service.filmography(ctx, record.TargetID, fanzaID, since)
		if err != nil {
			errs = append(errs, fmt.Errorf("list FANZA works for actor %s: %w", record.TargetID, err))
		} else {
			fanzaMovies, successes = movies, successes+1
		}
	}
	javdbAvailable := javdbID != "" && service.actorIDResolver != nil && service.actorIDResolver.JavdbAvailable(ctx)
	if javdbAvailable {
		sources++
		movies, hasMore, err := service.discover.ActorWorksPage(ctx, javdbID, 1)
		if err != nil {
			errs = append(errs, fmt.Errorf("list JavDB actor %s works: %w", javdbID, err))
		} else {
			if len(movies) == 0 && hasMore {
				slog.WarnContext(ctx, "JavDB actor page had no importable works", "actor_id", javdbID)
			}
			javdbMovies, successes = movies, successes+1
		}
	}
	if sources == 0 {
		return nil, domain.E(domain.KindInvalid, "JavDB 未登录且没有 FANZA 来源，无法追踪新作", nil)
	}
	if successes == 0 {
		return nil, errors.Join(errs...)
	}
	if len(errs) > 0 {
		slog.WarnContext(ctx, "actor check used one source", "fanza_id", fanzaID, "javdb_id", javdbID, "errors", errors.Join(errs...))
	}
	return mergeActorWorks(fanzaMovies, javdbMovies), nil
}

// mergeActorWorks combines the two listings. FANZA is authoritative: a work
// present in both keeps FANZA's fields. JavDB items without a catalogue number
// are dropped because they cannot be deduplicated across sources.
func mergeActorWorks(fanzaMovies, javdbMovies []domain.Movie) []domain.Movie {
	merged := make([]domain.Movie, 0, len(fanzaMovies)+len(javdbMovies))
	seen := make(map[string]bool, len(fanzaMovies)+len(javdbMovies))
	add := func(movie domain.Movie, source string) {
		key := codeid.Normalize(movie.Code)
		if key == "" {
			if source == "javdb" {
				return
			}
			key = movie.ID
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		if movieSource(movie) != source {
			movie.Sources = append([]domain.SourceID{{Provider: source, ID: movie.ID}}, movie.Sources...)
		}
		merged = append(merged, movie)
	}
	for _, movie := range fanzaMovies {
		add(movie, "fanza")
	}
	for _, movie := range javdbMovies {
		add(movie, "javdb")
	}
	return merged
}

func movieSource(movie domain.Movie) string {
	for _, source := range movie.Sources {
		if source.Provider == "fanza" || source.Provider == "javdb" {
			return source.Provider
		}
	}
	return ""
}

// spawnMovie records one new work of an actor subscription and adds it to the
// actor's catalogue index. Failures are logged and returned so the caller
// keeps the work unseen for a retry; one bad title must not stop the actor
// check.
func (service *Service) spawnMovie(ctx context.Context, origin *ent.Subscription, movie domain.Movie, source string, autoDownload bool) error {
	summary := domain.MovieSummary{ID: movie.ID, Code: movie.Code, Title: movie.Title, Cover: movie.Cover, ReleaseDate: movie.ReleaseDate}
	opts := AddMovieOptions{OriginID: &origin.ID, Source: source}
	if autoDownload {
		opts.AutoDownloadOrigin = string(subscription.AutoDownloadOriginNew)
	}
	if _, err := service.addMovie(ctx, summary, opts); err != nil {
		slog.WarnContext(ctx, "actor subscription could not track a work", "actor", origin.Title, "code", movie.Code, "error", err)
		return fmt.Errorf("track actor work %s: %w", movie.Code, err)
	}
	if err := service.recordActorWork(ctx, origin.ID, cursorMovieKey(movie)); err != nil {
		return err
	}
	return nil
}
