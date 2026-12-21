package app

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/monitor"
)

// followedActor lets the monitor read library actors, whose keys are actor
// profile ids, without depending on the actors package.
func followedActor(service *actors.Service) monitor.ActorLookup {
	return func(ctx context.Context, key string) (monitor.ActorIdentity, error) {
		id, err := strconv.Atoi(key)
		if err != nil || id < 1 {
			return monitor.ActorIdentity{}, domain.E(domain.KindInvalid, "演员编号无效", err)
		}
		identity, err := service.Identity(ctx, id)
		if err != nil {
			return monitor.ActorIdentity{}, err
		}
		return monitor.ActorIdentity{
			Key: strconv.Itoa(id), Name: identity.Name, Avatar: identity.Avatar, Names: identity.Names,
			FanzaID: identity.SourceIDs["fanza"], JavdbID: identity.SourceIDs["javdb"],
		}, nil
	}
}

// followedFilmography exposes the shared persisted actor filmography to the
// monitor, so follow checks and backfill read the same FANZA catalogue the
// actor page shows instead of fetching it again.
func followedFilmography(service *actors.Service) monitor.ActorFilmography {
	return func(ctx context.Context, key, fanzaID string, since time.Time) ([]domain.Movie, error) {
		id, err := service.FollowProfileID(ctx, key, fanzaID)
		if err != nil {
			return nil, err
		}
		works, err := service.Filmography(ctx, id, fanzaID, since)
		if err != nil {
			return nil, err
		}
		movies := make([]domain.Movie, 0, len(works))
		for _, work := range works {
			code := codeid.Normalize(work.Code)
			if code == "" {
				continue
			}
			movies = append(movies, domain.Movie{
				ID: code, Code: code, Title: work.Title, Cover: work.Cover,
				ReleaseDate: work.ReleaseDate,
				Sources:     []domain.SourceID{{Provider: "fanza", ID: code}},
			})
		}
		// The follow cursor expects newest works first.
		sort.SliceStable(movies, func(i, j int) bool {
			if movies[i].ReleaseDate != movies[j].ReleaseDate {
				if movies[i].ReleaseDate == "" {
					return false
				}
				if movies[j].ReleaseDate == "" {
					return true
				}
				return movies[i].ReleaseDate > movies[j].ReleaseDate
			}
			return movies[i].Code < movies[j].Code
		})
		return movies, nil
	}
}
