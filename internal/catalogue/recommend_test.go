package catalogue

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
)

type stubMetadataResolver struct {
	meta  domain.MovieMetadata
	err   error
	calls int
	ref   domain.MovieRef
}

func (resolver *stubMetadataResolver) Resolve(_ context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	resolver.calls++
	resolver.ref = ref
	return resolver.meta, resolver.err
}

func TestDetailWithRecommendationsUsesMetadataAndLocalRecommendations(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.Client

	other := db.Movie.Create().SetCode("SSIS-002").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("1030262").SetName("三上悠亜").AddMovieIDs(other.ID).ExecX(ctx)

	service := &Service{database: db}
	meta := domain.MovieMetadata{Detail: domain.MovieDetail{
		Movie: domain.Movie{Code: "SSIS-001", Title: "Title",
			Actors: []domain.Actor{{Provider: "fanza", ID: "1030262", Name: "三上悠亜"}}},
		Zone: domain.ZoneCensored,
	}}
	resolver := &stubMetadataResolver{meta: meta}
	service.SetMetadataResolver(resolver)

	detail, err := service.DetailWithRecommendations(ctx, "ssis-001", "")
	if err != nil {
		t.Fatal(err)
	}
	if resolver.calls != 1 || resolver.ref.Code != "SSIS-001" {
		t.Fatalf("resolver call = %d ref = %+v", resolver.calls, resolver.ref)
	}
	if detail.Code != "SSIS-001" || detail.Title != "Title" || detail.Zone != domain.ZoneCensored {
		t.Fatalf("detail = %+v", detail)
	}
	if len(detail.ActorMovies) != 1 || detail.ActorMovies[0].Code != "SSIS-002" {
		t.Fatalf("actor movies = %+v", detail.ActorMovies)
	}

	var saved domain.MovieDetail
	service.AttachRecommendations(ctx, meta, &saved)
	if len(saved.ActorMovies) != 1 || saved.ActorMovies[0].Code != "SSIS-002" {
		t.Fatalf("attached actor movies = %+v", saved.ActorMovies)
	}
}

func TestDetailWithRecommendationsPassesJavdbIDFromPath(t *testing.T) {
	service := &Service{}
	resolver := &stubMetadataResolver{meta: domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Code: "SSIS-001", Title: "Title",
	}}}}
	service.SetMetadataResolver(resolver)

	if _, err := service.DetailWithRecommendations(t.Context(), "ZY5eq", "SSIS-001"); err != nil {
		t.Fatal(err)
	}
	if resolver.ref.Code != "SSIS-001" || resolver.ref.JavdbID != "ZY5eq" {
		t.Fatalf("resolver ref = %+v", resolver.ref)
	}
}

func TestDetailWithRecommendationsPropagatesResolverErrors(t *testing.T) {
	service := &Service{}
	resolver := &stubMetadataResolver{err: domain.E(domain.KindUpstream, "resolve failed", nil)}
	service.SetMetadataResolver(resolver)

	if _, err := service.DetailWithRecommendations(t.Context(), "ssis-001", ""); !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("error = %v, want upstream", err)
	}
}

func TestDetailWithRecommendationsKeepsDetailWhenRecommendationsFail(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db := store.Client
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	service := &Service{database: db}
	meta := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Code: "SSIS-001", Title: "Title", Actors: []domain.Actor{{Name: "Actor"}},
	}}}
	service.SetMetadataResolver(&stubMetadataResolver{meta: meta})

	detail, err := service.DetailWithRecommendations(ctx, "ssis-001", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Code != "SSIS-001" || len(detail.ActorMovies) != 0 || len(detail.RelatedMovies) != 0 {
		t.Fatalf("detail = %+v", detail)
	}

	saved := domain.MovieDetail{ActorMovies: []domain.MovieReference{{Code: "KEEP-001"}}}
	service.AttachRecommendations(ctx, meta, &saved)
	if len(saved.ActorMovies) != 1 || saved.ActorMovies[0].Code != "KEEP-001" {
		t.Fatalf("attached detail changed on failure: %+v", saved)
	}
}

func TestDetailWithRecommendationsFallsBackToCatalogueForInvalidCodes(t *testing.T) {
	provider := &stubProviderWithMagnets{}
	service := newService(nil, provider, nil, unexpectedLocalState{t: t}, nil)
	defer service.Close()

	detail, err := service.DetailWithRecommendations(t.Context(), "movie-exact", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.ID != "SSIS-001" {
		t.Fatalf("detail = %+v", detail)
	}
}

// The library detail folds a profile's provider rows into one actor entry, so
// a movie linked only through another provider row of the same profile must
// still be recommended.
func TestLocalRecommendationsMatchOtherRowsOfTheSameProfile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.Client

	profile := db.ActorProfile.Create().SetMatchKey(domain.NormalizeActorName("三上悠亜")).SetName("三上悠亜").SaveX(ctx)
	current := db.Movie.Create().SetCode("SSIS-001").SaveX(ctx)
	other := db.Movie.Create().SetCode("SSIS-002").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("1030262").SetName("三上悠亜").
		SetProfileID(profile.ID).AddMovieIDs(current.ID).ExecX(ctx)
	db.Actor.Create().SetProvider("r18dev").SetSourceID("1030262").SetName("Yua Mikami").
		SetProfileID(profile.ID).AddMovieIDs(other.ID).ExecX(ctx)
	db.Movie.Create().SetCode("ABP-001").ExecX(ctx)

	service := &Service{database: db}
	detail := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{Code: "SSIS-001",
		Actors: []domain.Actor{{Provider: "fanza", ID: "1030262", Name: "三上悠亜"}}}}}
	actorMovies, _, err := service.LocalRecommendations(ctx, detail)
	if err != nil {
		t.Fatal(err)
	}
	if len(actorMovies) != 1 || actorMovies[0].Code != "SSIS-002" {
		t.Fatalf("actor movies = %+v", actorMovies)
	}
}
