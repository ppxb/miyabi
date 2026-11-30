package catalogue

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
)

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
