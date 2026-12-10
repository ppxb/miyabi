package catalogue

import (
	"context"
	"errors"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

const actorSearchDetailLimit = 3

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

// ResolveActorID finds an actor's JavDB id. Every known name spelling is
// searched until one actor id matches unambiguously. A false available result
// means no id was confirmed (the account is unavailable, the search found no
// match, or the name is ambiguous), so a later check retries it. Search and
// detail failures return an error instead of a negative result.
func (service *Service) ResolveActorID(ctx context.Context, names []string) (string, bool, error) {
	if !service.JavdbAvailable(ctx) {
		return "", false, nil
	}
	var (
		movies     []domain.Movie
		seenMovies = make(map[string]bool)
		searchErrs []error
		ambiguous  error
	)
	for _, name := range actorSearchNames(names) {
		found, err := service.javdb.Search(ctx, name, domain.SearchOptions{Page: 1, Limit: 50})
		if err != nil {
			if domain.IsKind(err, domain.KindUnauthorized) {
				return "", false, nil
			}
			searchErrs = append(searchErrs, err)
			continue
		}
		for _, movie := range found {
			if movie.ID == "" || seenMovies[movie.ID] {
				continue
			}
			seenMovies[movie.ID] = true
			movies = append(movies, movie)
		}
		id, matchErr := matchActorID(found, names)
		if matchErr != nil {
			if ambiguous == nil {
				ambiguous = matchErr
			}
			continue
		}
		if id != "" {
			return id, true, nil
		}
	}
	if ambiguous != nil {
		return "", true, ambiguous
	}
	// Search cards may omit the cast; inspect a few detail pages (public web)
	// for the actor link before concluding this name has no JavDB page.
	var detailErrs []error
	for index, movie := range movies {
		if index >= actorSearchDetailLimit || movie.ID == "" {
			break
		}
		detail, err := service.javdb.MovieDetail(ctx, movie.ID)
		if err != nil {
			detailErrs = append(detailErrs, err)
			continue
		}
		id, matchErr := matchActorID([]domain.Movie{detail.Movie}, names)
		if matchErr != nil {
			if ambiguous == nil {
				ambiguous = matchErr
			}
			continue
		}
		if id != "" {
			return id, true, nil
		}
	}
	if ambiguous != nil {
		return "", true, ambiguous
	}
	if errs := append(searchErrs, detailErrs...); len(errs) > 0 {
		return "", true, errors.Join(errs...)
	}
	return "", false, nil
}

// actorSearchNames expands bracketed provider spellings such as
// "河北彩花（河北彩伽）" into every name that may identify the actor.
func actorSearchNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	result := make([]string, 0, len(names))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		result = append(result, name)
	}
	for _, name := range names {
		primary, aliases := domain.SplitActorName(name)
		add(primary)
		for _, alias := range aliases {
			add(alias)
		}
		add(name)
	}
	return result
}

// matchActorID returns the single actor id that appears under one of the known
// names. Multiple matching ids are an ambiguity: choosing the most frequent one
// could bind the subscription to the wrong actor.
func matchActorID(movies []domain.Movie, names []string) (string, error) {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		for _, key := range actorNameKeys(name) {
			wanted[key] = true
		}
	}
	matched := make(map[string]bool)
	for _, movie := range movies {
		for _, actor := range movie.Actors {
			if actor.ID == "" {
				continue
			}
			for _, key := range actorNameKeys(actor.Name) {
				if wanted[key] {
					matched[actor.ID] = true
					break
				}
			}
		}
	}
	if len(matched) == 0 {
		return "", nil
	}
	if len(matched) > 1 {
		return "", domain.E(domain.KindConflict, "JavDB 搜索到多位同名演员，无法确定要追踪哪一位", nil)
	}
	for id := range matched {
		return id, nil
	}
	return "", nil
}

func actorNameKeys(name string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	primary, aliases := domain.SplitActorName(name)
	keys := make([]string, 0, 1+len(aliases))
	if key := domain.NormalizeActorName(primary); key != "" {
		keys = append(keys, key)
	}
	for _, alias := range aliases {
		if key := domain.NormalizeActorName(alias); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}
