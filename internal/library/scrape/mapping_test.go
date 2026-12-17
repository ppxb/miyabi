package scrape

import (
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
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

func TestSaveMovieMetadataParsesCommonReleaseDateFormats(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
	}{
		{"2024-01-02", "2024-01-02"},
		{"2024-01-02 03:04:05", "2024-01-02"},
		{"2024-01-02T03:04:05+09:00", "2024-01-02"},
		{"2024/01/02", "2024-01-02"},
		{"2024.01.02", "2024-01-02"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			ctx := t.Context()
			store, err := database.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			record := store.Client.Movie.Create().SetCode("ABP-123").SaveX(ctx)
			tx, err := store.Client.Tx(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := SaveMovieMetadata(ctx, tx, record.ID, nfo.Movie{Code: "ABP-123", Premiered: tc.raw}); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			got := store.Client.Movie.GetX(ctx, record.ID)
			if got.ReleaseDate.Format(time.DateOnly) != tc.want {
				t.Fatalf("release date = %q, want %q", got.ReleaseDate.Format(time.DateOnly), tc.want)
			}
		})
	}
}

func TestSaveMovieMetadataSharesNormalizedNFOTORActorIdentity(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	first := store.Client.Movie.Create().SetCode("ABP-101").SaveX(ctx)
	second := store.Client.Movie.Create().SetCode("ABP-102").SaveX(ctx)
	save := func(movieID int, doc nfo.Movie) {
		t.Helper()
		tx, err := store.Client.Tx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveMovieMetadata(ctx, tx, movieID, doc); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	save(first.ID, nfo.Movie{Code: "ABP-101", Actors: []nfo.Actor{{Name: "三上 悠亜"}}})
	save(second.ID, nfo.Movie{Code: "ABP-102", Actors: []nfo.Actor{{Name: "三上悠亜", Gender: "female", Thumb: "https://example.test/a.jpg"}}})

	records := store.Client.Actor.Query().Where(actor.ProviderEQ("nfo")).AllX(ctx)
	if len(records) != 1 {
		t.Fatalf("nfo actors = %d, want one shared row", len(records))
	}
	shared := records[0]
	if shared.SourceID != domain.NormalizeActorName("三上悠亜") || shared.Gender != actor.GenderFemale ||
		shared.Avatar == nil || *shared.Avatar != "https://example.test/a.jpg" {
		t.Fatalf("shared actor = %+v", shared)
	}
	for _, movieID := range []int{first.ID, second.ID} {
		if count := store.Client.Movie.GetX(ctx, movieID).QueryActors().Where(actor.IDEQ(shared.ID)).CountX(ctx); count != 1 {
			t.Fatalf("movie %d linked actors = %d, want 1", movieID, count)
		}
	}
}
