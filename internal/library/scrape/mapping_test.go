package scrape

import (
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/movie"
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

// Male performers stay as movie cast rows with gender male but never get a
// catalog profile.
func TestSaveMovieMetadataStoresMaleActorsWithoutProfile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := store.Client.Movie.Create().SetCode("ABP-124").SaveX(ctx)
	tx, err := store.Client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveMovieMetadata(ctx, tx, record.ID, nfo.Movie{Code: "ABP-124", Actors: []nfo.Actor{
		{Provider: "javdb", ID: "f1", Name: "彩月七緒", Gender: "female"},
		{Provider: "javdb", ID: "m1", Name: "神けんたろう", Gender: "male"},
	}}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	male := store.Client.Actor.Query().
		Where(actor.ProviderEQ("javdb"), actor.SourceIDEQ("m1")).OnlyX(ctx)
	if male.Gender != actor.GenderMale {
		t.Fatalf("male gender = %q, want male", male.Gender)
	}
	if store.Client.ActorProfile.Query().
		Where(actorprofile.HasSourcesWith(actor.ProviderEQ("javdb"), actor.SourceIDEQ("m1"))).ExistX(ctx) {
		t.Fatal("male performer was linked to a profile")
	}
	if !store.Client.ActorProfile.Query().
		Where(actorprofile.HasSourcesWith(actor.ProviderEQ("javdb"), actor.SourceIDEQ("f1"))).ExistX(ctx) {
		t.Fatal("female performer was not linked to a profile")
	}
	if n := store.Client.Actor.Query().Where(actor.HasMoviesWith(movie.IDEQ(record.ID))).CountX(ctx); n != 2 {
		t.Fatalf("movie actors = %d, want 2", n)
	}
}

// Legacy JavDB rows recorded as unknown are marked male and detached from any
// profile once a movie is scraped again.
func TestMarkMaleActorsCorrectsLegacyUnknownRow(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	legacy := store.Client.Actor.Create().SetProvider("javdb").SetSourceID("g0BEA").
		SetName("神けんたろう").SetGender(actor.GenderUnknown).SaveX(ctx)
	profile := store.Client.ActorProfile.Create().SetMatchKey("神けんたろう").SetName("神けんたろう").SaveX(ctx)
	legacy.Update().SetProfileID(profile.ID).ExecX(ctx)

	tx, err := store.Client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := markMaleActors(ctx, tx, []nfo.Actor{
		{Provider: "javdb", ID: "g0BEA", Name: "神けんたろう", Gender: "male"},
	}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := store.Client.Actor.GetX(ctx, legacy.ID); got.Gender != actor.GenderMale {
		t.Fatalf("gender = %q, want male", got.Gender)
	}
	if store.Client.ActorProfile.Query().
		Where(actorprofile.HasSourcesWith(actor.ProviderEQ("javdb"), actor.SourceIDEQ("g0BEA"))).ExistX(ctx) {
		t.Fatal("legacy male row stayed linked to a profile")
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
