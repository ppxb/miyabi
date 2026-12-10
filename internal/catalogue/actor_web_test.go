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

func TestMatchActorIDRejectsAmbiguousName(t *testing.T) {
	movies := []domain.Movie{
		{Actors: []domain.Actor{{ID: "A", Name: "ひなの花音"}, {ID: "B", Name: "Other"}}},
		{Actors: []domain.Actor{{ID: "A", Name: "ひなの 花音"}}},
		{Actors: []domain.Actor{{ID: "C", Name: "ひなの花音"}}},
	}
	id, err := matchActorID(movies, []string{"ひなの花音"})
	if !domain.IsKind(err, domain.KindConflict) || id != "" {
		t.Fatalf("matchActorID = %q err=%v, want a conflict", id, err)
	}
}

func TestMatchActorIDNormalizesAliasesAndWidth(t *testing.T) {
	movies := []domain.Movie{
		{Actors: []domain.Actor{{ID: "A", Name: "河北彩花（河北彩伽）"}}},
		{Actors: []domain.Actor{{ID: "B", Name: "ＡＢＣ　１２３"}}},
	}
	if id, err := matchActorID(movies[:1], []string{"河北彩花"}); err != nil || id != "A" {
		t.Fatalf("alias match = %q err=%v, want A", id, err)
	}
	if id, err := matchActorID(movies[1:], []string{"abc 123"}); err != nil || id != "B" {
		t.Fatalf("width match = %q err=%v, want B", id, err)
	}
}

func TestResolveActorIDSearchesEveryName(t *testing.T) {
	client := &actorSearchClient{movies: []domain.Movie{{ID: "movie-1"}}}
	service := searchService(t, client)
	if _, _, err := service.ResolveActorID(context.Background(), []string{"First", "Second"}); err != nil {
		t.Fatal(err)
	}
	if len(client.keywords) != 2 || client.keywords[0] != "First" || client.keywords[1] != "Second" {
		t.Fatalf("searched names = %v, want both aliases", client.keywords)
	}
}

func TestResolveActorIDNoMatchIsRetryable(t *testing.T) {
	service := searchService(t, &actorSearchClient{
		movies: []domain.Movie{{ID: "movie-1"}},
	})
	id, available, err := service.ResolveActorID(context.Background(), []string{"Example"})
	if err != nil {
		t.Fatal(err)
	}
	if available || id != "" {
		t.Fatalf("no-match resolver = %q available=%v, want a retryable miss", id, available)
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
	keywords  []string
}

func (*actorSearchClient) Close() {}

func (c *actorSearchClient) Search(_ context.Context, keyword string, _ domain.SearchOptions) ([]domain.Movie, error) {
	c.keywords = append(c.keywords, keyword)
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
