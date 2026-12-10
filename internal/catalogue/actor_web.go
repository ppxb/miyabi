package catalogue

import (
	"context"
	"errors"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

// ActorWorksPage lists one page of an actor's works from JavDB's public actor
// page. The App API stays reserved for user-initiated catalogue calls.
func (service *Service) ActorWorksPage(ctx context.Context, actorID string, page int) ([]domain.Movie, bool, error) {
	source, ok := service.javdb.(interface {
		ActorWorksPage(context.Context, string, int) ([]domain.Movie, bool, error)
	})
	if !ok {
		return nil, false, errors.New("JavDB actor pages are unavailable")
	}
	return source.ActorWorksPage(ctx, actorID, page)
}

// JavdbAvailable reports whether the optional JavDB account is logged in.
func (service *Service) JavdbAvailable(ctx context.Context) bool {
	status, err := service.JavDBStatus(ctx)
	return err == nil && status.Authenticated
}

// ResolveActorID finds an actor's JavDB id with one authenticated search. The
// available result is false when the account is not logged in; JavDB is then
// skipped entirely by the caller.
func (service *Service) ResolveActorID(ctx context.Context, names []string) (string, bool, error) {
	if !service.JavdbAvailable(ctx) {
		return "", false, nil
	}
	name := firstActorName(names)
	if name == "" {
		return "", true, nil
	}
	movies, err := service.javdb.Search(ctx, name, domain.SearchOptions{Page: 1, Limit: 50})
	if err != nil {
		if domain.IsKind(err, domain.KindUnauthorized) {
			return "", false, nil
		}
		return "", true, err
	}
	if id := matchActorID(movies, names); id != "" {
		return id, true, nil
	}
	// Search cards may omit the cast; inspect a few detail pages (public web)
	// for the actor link before giving up.
	var fallbackErrs []error
	for index, movie := range movies {
		if index >= 3 || movie.ID == "" {
			break
		}
		detail, err := service.javdb.MovieDetail(ctx, movie.ID)
		if err != nil {
			fallbackErrs = append(fallbackErrs, err)
			continue
		}
		if id := matchActorID([]domain.Movie{detail.Movie}, names); id != "" {
			return id, true, nil
		}
	}
	if len(fallbackErrs) > 0 {
		// A transient web failure is not a definitive no-match; leave the
		// lookup unresolved so a later check retries it.
		return "", true, errors.Join(fallbackErrs...)
	}
	return "", true, nil
}

func firstActorName(names []string) string {
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}

func matchActorID(movies []domain.Movie, names []string) string {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		if key := compactActorName(name); key != "" {
			wanted[key] = true
		}
	}
	counts := make(map[string]int)
	best := ""
	for _, movie := range movies {
		for _, actor := range movie.Actors {
			if actor.ID == "" || !wanted[compactActorName(actor.Name)] {
				continue
			}
			counts[actor.ID]++
			if best == "" || counts[actor.ID] > counts[best] {
				best = actor.ID
			}
		}
	}
	return best
}

func compactActorName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), ""))
}
