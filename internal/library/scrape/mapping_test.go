package scrape

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/nfo"
)

// A later save that does not supply an avatar or a gender keeps the values the
// previous save stored for the same actor row.
func TestSaveMovieMetadataKeepsExistingActorAvatarAndGender(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := store.Client.Movie.Create().SetCode("ABP-123").SaveX(ctx)

	save := func(doc nfo.Movie) {
		t.Helper()
		tx, err := store.Client.Tx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveMovieMetadata(ctx, tx, record.ID, doc); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	save(nfo.Movie{Code: "ABP-123", Actors: []nfo.Actor{{
		Provider: "fanza", ID: "a1", Name: "三上悠亜",
		Gender: "female", Thumb: "https://example.test/avatar.jpg",
	}}})
	save(nfo.Movie{Code: "ABP-123", Actors: []nfo.Actor{{
		Provider: "fanza", ID: "a1", Name: "三上悠亜",
	}}})

	got := store.Client.Actor.Query().
		Where(actor.ProviderEQ("fanza"), actor.SourceIDEQ("a1")).OnlyX(ctx)
	if got.Gender != actor.GenderFemale || got.Avatar == nil || *got.Avatar != "https://example.test/avatar.jpg" {
		t.Fatalf("actor = %+v, want the stored avatar and gender", got)
	}
}
