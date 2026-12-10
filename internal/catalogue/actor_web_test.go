package catalogue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/javdb"
)

func TestMatchActorIDUsesTheMostFrequentNameMatch(t *testing.T) {
	movies := []domain.Movie{
		{Actors: []domain.Actor{{ID: "A", Name: "ひなの花音"}, {ID: "B", Name: "Other"}}},
		{Actors: []domain.Actor{{ID: "A", Name: "ひなの 花音"}}},
		{Actors: []domain.Actor{{ID: "C", Name: "ひなの花音"}}},
	}
	if got := matchActorID(movies, []string{"ひなの花音"}); got != "A" {
		t.Fatalf("matchActorID = %q, want A", got)
	}
}

func TestResolveActorIDSkipsWhenLoggedOut(t *testing.T) {
	service := &Service{}
	id, available, err := service.ResolveActorID(context.Background(), []string{"Example"})
	if err != nil {
		t.Fatal(err)
	}
	if available || id != "" {
		t.Fatalf("logged-out resolver = %q available=%v", id, available)
	}
}

func TestResolveActorIDUsesDetailPageFallback(t *testing.T) {
	service := searchService(t, &actorSearchClient{
		movies: []domain.Movie{{ID: "movie-1"}},
		detail: domain.MovieDetail{Movie: domain.Movie{
			Actors: []domain.Actor{{ID: "actor-1", Name: "Example"}},
		}},
	})
	id, available, err := service.ResolveActorID(context.Background(), []string{"Example"})
	if err != nil || !available || id != "actor-1" {
		t.Fatalf("resolved = %q available=%v err=%v", id, available, err)
	}
}

func TestResolveActorIDRetriesAfterDetailFailure(t *testing.T) {
	service := searchService(t, &actorSearchClient{
		movies:    []domain.Movie{{ID: "movie-1"}},
		detailErr: errors.New("JavDB challenge"),
	})
	id, available, err := service.ResolveActorID(context.Background(), []string{"Example"})
	if err == nil {
		t.Fatal("a transient detail failure must surface so the lookup stays unresolved")
	}
	if !available || id != "" {
		t.Fatalf("resolved = %q available=%v", id, available)
	}
}

func searchService(t *testing.T, client JavDBClient) *Service {
	t.Helper()
	account, err := javdb.New(javdb.Options{DeviceUUID: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(account.Close)
	account.RestoreSession("test-token", time.Time{})
	return &Service{
		javdb:        client,
		javdbAccount: account,
		javdbConfig:  javdb.Config{Username: "test", Password: "test"},
	}
}

type actorSearchClient struct {
	movies    []domain.Movie
	detail    domain.MovieDetail
	detailErr error
}

func (*actorSearchClient) Close() {}

func (c *actorSearchClient) Search(context.Context, string, domain.SearchOptions) ([]domain.Movie, error) {
	return c.movies, nil
}

func (*actorSearchClient) Browse(context.Context, domain.BrowseOptions) ([]domain.Movie, error) {
	return nil, nil
}

func (c *actorSearchClient) MovieDetail(context.Context, string) (domain.MovieDetail, error) {
	return c.detail, c.detailErr
}

func (*actorSearchClient) FetchMedia(context.Context, string) (domain.Media, error) {
	return domain.Media{}, nil
}
