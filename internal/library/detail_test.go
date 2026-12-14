package library

import (
	"slices"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/nfo"
)

func TestDetailSourceRequiresMountedAccount(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	film := lib.database.Movie.Create().SetCode("ABP-777").SaveX(ctx)
	lib.database.File.Create().SetFileID("detail-local").SetName("ABP-777.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(enableTestLocalRoot(t, lib.Service)).
		SetPath("sub/ABP-777.mp4").SetMovieID(film.ID).ExecX(ctx)
	lib.database.File.Create().SetFileID("detail-unmounted").SetName("ABP-777-UC.mp4").SetSize(1).
		SetAccountID("unknown-account").SetRootID("unknown-root").SetMovieID(film.ID).ExecX(ctx)

	detail, err := lib.Movie(ctx, film.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Source != "" || len(detail.FileSources) != 0 {
		t.Fatalf("unmounted source badge = %q, sources = %v", detail.Source, detail.FileSources)
	}
	if detail.HasUncensored || detail.HasSubtitle {
		t.Fatal("unmounted file contributed display flags")
	}
}

func TestSavedDetailNeedsNoJavDBAndKeepsSourceIdentities(t *testing.T) {
	lib, _, payload := libraryFixture(t)
	ctx := t.Context()
	doc := nfo.Movie{Code: "ABP-123", Title: "Official title", Zone: domain.ZoneCensored,
		IDs:    []nfo.UniqueID{{Type: "fanza", Value: "abp00123"}},
		Rating: 4.2, RatingSource: "fanza", RatingMax: 5,
		Actors: []nfo.Actor{{Provider: "fanza", ID: "actor", Name: "Actor"}},
		Tags:   []nfo.Tag{{Provider: "fanza", ID: "tag", Name: "Tag"}},
		Studio: nfo.Entity{Provider: "fanza", ID: "maker", Name: "Maker"},
		Images: []domain.ImageCandidate{{Provider: "fanza", URL: "https://image.example/cover.jpg", Role: "cover"},
			{Provider: "fanza", URL: "https://image.example/preview.jpg", Thumbnail: "https://image.example/preview-thumb.jpg", Role: "preview"},
			{Provider: "fc2", URL: "https://image.example/fc2-preview.jpg", Role: "preview"}},
	}
	film := lib.database.Movie.Create().SetCode(doc.Code).
		SetPoster("/api/library/artwork/poster").SetFanarts([]string{"/api/library/artwork/full"}).SaveX(ctx)
	file := lib.database.File.Create().SetFileID("detail-video").SetName(doc.Code + ".mp4").SetSize(1024).
		SetAccountID(payload.Source.AccountID).SetRootID(payload.Source.Directory.ID).SetMovieID(film.ID).SaveX(ctx)
	jobsBefore := lib.database.Task.Query().CountX(ctx)
	pending, err := lib.Movie(ctx, film.ID)
	if err != nil || pending.Code != doc.Code || pending.ScrapeStatus != movie.ScrapeStatusPending ||
		pending.Actors == nil || pending.Tags == nil || pending.PreviewImages == nil {
		t.Fatalf("pending detail = %+v, %v", pending, err)
	}
	if _, err := lib.Preview(ctx, film.ID, 0); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("pending preview: %v", err)
	}
	encoded, err := nfo.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := nfo.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	film.Update().SetMetadata(&restored).SetScrapeStatus(movie.ScrapeStatusDone).ExecX(ctx)
	detail, err := lib.Movie(ctx, film.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LibraryID != film.ID || detail.ID != doc.Code || detail.Title != doc.Title || detail.Zone != doc.Zone {
		t.Fatalf("wrong saved detail: %+v", detail)
	}
	if detail.Rating != 8.4 || detail.RatingSource != "fanza" || detail.RatingMax != 10 || detail.Actors[0].Provider != "fanza" || detail.Maker.Provider != "fanza" {
		t.Fatalf("source identity lost: %+v", detail)
	}
	if detail.Source != "115" || !slices.Equal(detail.FileSources, []string{"115"}) {
		t.Fatalf("detail source badge = %q, sources = %v", detail.Source, detail.FileSources)
	}
	if detail.Cover != "/api/library/artwork/full" || len(detail.PreviewImages) != 2 || !strings.Contains(detail.PreviewImages[0].Original, "/previews/0?v=") {
		t.Fatalf("wrong artwork projection: %+v", detail)
	}
	if !strings.Contains(detail.PreviewImages[0].Thumbnail, "&thumb=1") || detail.PreviewImages[1].Thumbnail != detail.PreviewImages[1].Original {
		t.Fatalf("preview thumbnails not projected: %+v", detail.PreviewImages)
	}
	for i, want := range doc.Images[1:] {
		candidate, err := lib.Preview(ctx, film.ID, i)
		if err != nil || candidate != want {
			t.Fatalf("preview lost source: %+v %v", candidate, err)
		}
	}
	if _, err := lib.Preview(ctx, film.ID, 2); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing preview: %v", err)
	}
	if lib.database.Task.Query().CountX(ctx) != jobsBefore {
		t.Fatal("opening details started work")
	}
	file.Update().SetAccountID("other-account").ExecX(ctx)
	if _, err := lib.Movie(ctx, film.ID); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("detail escaped library scope: %v", err)
	}
	if _, err := lib.Preview(ctx, film.ID, 0); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("preview escaped library scope: %v", err)
	}
}

// FANZA and r18.dev name one actress in kanji and romaji; both rows belong to
// one actor profile, so the detail lists her once under the profile name.
func TestDetailFoldsActorSpellingsOfOneProfile(t *testing.T) {
	lib, _, payload := libraryFixture(t)
	ctx := t.Context()
	doc := nfo.Movie{Code: "SSIS-001", Title: "Title", Actors: []nfo.Actor{
		{Provider: "fanza", ID: "1030262", Name: "三上悠亜"},
		{Provider: "r18dev", ID: "1030262", Name: "Yua Mikami"},
		{Provider: "fanza", ID: "9", Name: "Other"},
	}}
	film := lib.database.Movie.Create().SetCode(doc.Code).SetMetadata(&doc).
		SetScrapeStatus(movie.ScrapeStatusDone).SaveX(ctx)
	lib.database.File.Create().SetFileID("fold-video").SetName(doc.Code + ".mp4").SetSize(1).
		SetAccountID(payload.Source.AccountID).SetRootID(payload.Source.Directory.ID).SetMovieID(film.ID).ExecX(ctx)
	profile := lib.database.ActorProfile.Create().
		SetMatchKey(domain.NormalizeActorName("三上悠亜")).SetName("三上 悠亜（档案名）").SaveX(ctx)
	lib.database.Actor.Create().SetProvider("fanza").SetSourceID("1030262").SetName("三上悠亜").
		SetProfileID(profile.ID).AddMovieIDs(film.ID).ExecX(ctx)
	lib.database.Actor.Create().SetProvider("r18dev").SetSourceID("1030262").SetName("Yua Mikami").
		SetProfileID(profile.ID).AddMovieIDs(film.ID).ExecX(ctx)

	detail, err := lib.Movie(ctx, film.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Actors) != 2 || detail.Actors[0].Name != "三上 悠亜（档案名）" || detail.Actors[0].Provider != "fanza" ||
		detail.Actors[1].Name != "Other" {
		t.Fatalf("actors = %+v", detail.Actors)
	}
}
