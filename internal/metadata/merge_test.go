package metadata

import (
	"reflect"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

// mergeForTest applies the production plot-fallback rule for merge tests.
func mergeForTest(results []domain.MovieMetadata) domain.MovieMetadata {
	return merge(results, func(provider string) bool { return provider == "javdb" })
}

func TestMergeFillsFieldsBySourceOrder(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Zone = domain.ZoneUnknown
	official.Detail.Rating, official.Detail.RatingMax = 4.8, 5
	official.Detail.Tags = append(official.Detail.Tags, domain.Tag{Provider: "fanza", ID: "official-only", Name: "Official genre"})
	official.Images = []domain.ImageCandidate{
		{Provider: "fanza", Role: "cover", URL: "https://official.example/large.jpg"},
		{Provider: "fanza", Role: "preview", URL: "https://official.example/preview.jpg"},
	}
	catalogue := completeFixture("javdb", "ABP-123")
	catalogue.Detail.Zone = domain.ZoneCensored
	catalogue.Detail.OriginTitle = "Original title"
	catalogue.Detail.Rating, catalogue.Detail.RatingMax = 4.2, 5
	catalogue.Detail.Series = &domain.Series{Provider: "javdb", ID: "series", Name: "Series"}
	catalogue.Detail.Director = &domain.Director{Provider: "javdb", ID: "director", Name: "Director"}
	catalogue.Images = []domain.ImageCandidate{
		{Provider: "javdb", Role: "cover", URL: "https://catalogue.example/cover.jpg"},
		{Provider: "javdb", Role: "preview", URL: "https://catalogue.example/preview.jpg"},
		{Provider: "javdb", Role: "preview", URL: "https://official.example/preview.jpg"},
	}
	input := []domain.MovieMetadata{official, catalogue}
	got := mergeForTest(input)
	// Source order wins: the first source (fanza) fills the fields it has; javdb
	// only supplements what fanza leaves empty (origin title, series, director).
	if got.Detail.Title != "fanza title" || got.Detail.OriginTitle != "Original title" ||
		got.Detail.Zone != domain.ZoneCensored || got.Detail.Rating != 4.8 || got.Detail.RatingSource != "fanza" {
		t.Fatalf("incorrect field priority: %+v", got.Detail)
	}
	if !reflect.DeepEqual(got.Detail.Actors, official.Detail.Actors) || !reflect.DeepEqual(got.Detail.Tags, official.Detail.Tags) ||
		!reflect.DeepEqual(got.Detail.Maker, official.Detail.Maker) || !reflect.DeepEqual(got.Detail.Series, catalogue.Detail.Series) || !reflect.DeepEqual(got.Detail.Director, catalogue.Detail.Director) {
		t.Fatalf("entity identities not merged by source order: %+v", got.Detail)
	}
	// Preview galleries are not unioned: the catalogue source has the larger
	// gallery, so its two previews replace the official source's single one.
	if len(got.Images) != 4 || !reflect.DeepEqual(got.Images[0], official.Images[0]) ||
		!reflect.DeepEqual(got.Images[1:], catalogue.Images) ||
		len(got.Detail.PreviewImages) != 2 || !got.Detail.HasPreview {
		t.Fatalf("artwork candidates lost or duplicated: %+v", got)
	}
	if input[0].Detail.Sources[0].Provider != "fanza" || official.Detail.Tags[0].Provider != "fanza" {
		t.Fatal("merge mutated source results")
	}
}

func TestMergeKeepsTheMostCompletePreviewGallery(t *testing.T) {
	small := fixture("fanza", "ABP-123", "fanza title")
	small.Images = []domain.ImageCandidate{
		{Provider: "fanza", Role: "preview", URL: "https://fanza.example/preview-1.jpg"},
	}
	large := fixture("avmoo", "ABP-123", "avmoo title")
	large.Images = []domain.ImageCandidate{
		{Provider: "avmoo", Role: "preview", URL: "https://avmoo.example/preview-1.jpg"},
		{Provider: "avmoo", Role: "preview", URL: "https://avmoo.example/preview-2.jpg"},
		{Provider: "avmoo", Role: "preview", URL: "https://avmoo.example/preview-3.jpg"},
	}
	tie := fixture("jav321", "ABP-123", "jav321 title")
	tie.Images = []domain.ImageCandidate{
		{Provider: "jav321", Role: "preview", URL: "https://jav321.example/preview-1.jpg"},
		{Provider: "jav321", Role: "preview", URL: "https://jav321.example/preview-2.jpg"},
		{Provider: "jav321", Role: "preview", URL: "https://jav321.example/preview-3.jpg"},
	}
	got := mergeForTest([]domain.MovieMetadata{small, large, tie})
	want := []domain.PreviewImage{
		{Original: "https://avmoo.example/preview-1.jpg", Thumbnail: "https://avmoo.example/preview-1.jpg"},
		{Original: "https://avmoo.example/preview-2.jpg", Thumbnail: "https://avmoo.example/preview-2.jpg"},
		{Original: "https://avmoo.example/preview-3.jpg", Thumbnail: "https://avmoo.example/preview-3.jpg"},
	}
	if !reflect.DeepEqual(got.Detail.PreviewImages, want) {
		t.Fatalf("previews=%+v", got.Detail.PreviewImages)
	}
	for _, image := range got.Images {
		if image.Role == "preview" && image.Provider != "avmoo" {
			t.Fatalf("kept preview from another source: %+v", image)
		}
	}
}

func TestMergePrefersOfficialPlotOverJavDB(t *testing.T) {
	official := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Sources: []domain.SourceID{{Provider: "heyzo", ID: "1234"}},
		Code:    "HEYZO-1234", Title: "T", Plot: "official plot",
	}}}
	catalogue := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Sources: []domain.SourceID{{Provider: "javdb", ID: "x"}},
		Code:    "HEYZO-1234", Title: "T", Plot: "javdb plot",
	}}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if got.Detail.Plot != "official plot" || got.Detail.FieldSources["plot"] != "heyzo" {
		t.Fatalf("plot priority = %q/%q", got.Detail.Plot, got.Detail.FieldSources["plot"])
	}
	official.Detail.Plot = ""
	got = mergeForTest([]domain.MovieMetadata{official, catalogue})
	if got.Detail.Plot != "javdb plot" || got.Detail.FieldSources["plot"] != "javdb" {
		t.Fatalf("javdb plot fallback = %q/%q", got.Detail.Plot, got.Detail.FieldSources["plot"])
	}
}

func TestMergeOfficialFillsBeforeJavDBSupplements(t *testing.T) {
	catalogue := fixture("javdb", "ABP-123", "Catalogue title")
	official := completeFixture("fanza", "ABP-123")
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if got.Detail.Title != "fanza title" || got.Detail.Maker.Provider != "fanza" || got.Detail.Actors[0].Provider != "fanza" ||
		len(got.Detail.PreviewImages) != 1 || got.Detail.FieldSources["title"] != "fanza" || got.Detail.FieldSources["tags"] != "fanza" {
		t.Fatalf("official fields did not win: %+v", got)
	}
}

func TestMergeTitlePrefersOriginTitle(t *testing.T) {
	source := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Sources: []domain.SourceID{{Provider: "x", ID: "1"}},
		Code:    "ABP-1", Title: "本地化标题", OriginTitle: "日本語タイトル",
	}}}
	got := mergeForTest([]domain.MovieMetadata{source})
	if got.Detail.Title != "日本語タイトル" || got.Detail.OriginTitle != "日本語タイトル" || got.Detail.FieldSources["title"] != "x" {
		t.Fatalf("title should prefer the origin title: title=%q origin=%q src=%q", got.Detail.Title, got.Detail.OriginTitle, got.Detail.FieldSources["title"])
	}
}

func TestMergeKeepsPreviewThumbnails(t *testing.T) {
	source := domain.MovieMetadata{
		Detail: domain.MovieDetail{Movie: domain.Movie{
			Sources: []domain.SourceID{{Provider: "avmoo", ID: "movie"}},
			Code:    "ABP-1", Title: "T",
		}},
		Images: []domain.ImageCandidate{
			{Provider: "avmoo", Role: "preview", URL: "https://jp.netcdn.space/sample-1.jpg", Thumbnail: "https://file.netcdn.space/sample-1.jpg"},
			{Provider: "avmoo", Role: "preview", URL: "https://jp.netcdn.space/sample-2.jpg"},
		},
	}
	got := mergeForTest([]domain.MovieMetadata{source})
	if len(got.Detail.PreviewImages) != 2 ||
		got.Detail.PreviewImages[0].Thumbnail != "https://file.netcdn.space/sample-1.jpg" ||
		got.Detail.PreviewImages[1].Thumbnail != "https://jp.netcdn.space/sample-2.jpg" {
		t.Fatalf("previews=%+v", got.Detail.PreviewImages)
	}
}

// Tags come from the highest-priority source that has them, so one tag is not
// stored once per language.
func TestMergeKeepsTagsFromTheFirstSourceThatHasThem(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	catalogue := completeFixture("javdb", "ABP-123")
	catalogue.Detail.Tags = []domain.Tag{{Provider: "javdb", ID: "t1", Name: "中出"}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Tags) != 1 || got.Detail.Tags[0].Provider != "fanza" || got.Detail.FieldSources["tags"] != "fanza" {
		t.Fatalf("tags=%+v sources=%+v", got.Detail.Tags, got.Detail.FieldSources)
	}
}

// A later source still supplies tags when the preferred one has none.
func TestMergeUsesLaterSourceTagsWhenPreferredHasNone(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Tags = nil
	catalogue := completeFixture("javdb", "ABP-123")
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Tags) != 1 || got.Detail.Tags[0].Provider != "javdb" || got.Detail.FieldSources["tags"] != "javdb" {
		t.Fatalf("tags=%+v sources=%+v", got.Detail.Tags, got.Detail.FieldSources)
	}
}

func TestMergeFillsMissingActorAvatarAndAdoptsItsSource(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Actors = []domain.Actor{{Provider: "fanza", ID: "fanza-actor", Name: "Shared Actor"}}
	catalogue := completeFixture("avmoo", "ABP-123")
	catalogue.Detail.Actors = []domain.Actor{{
		Provider: "avmoo", ID: "avmoo-actor", Name: "shared actor",
		Avatar: "https://file.netcdn.space/avatar/shared.jpg",
	}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Actors) != 1 {
		t.Fatalf("actors=%+v", got.Detail.Actors)
	}
	want := domain.Actor{Provider: "avmoo", ID: "avmoo-actor", Name: "Shared Actor", Avatar: "https://file.netcdn.space/avatar/shared.jpg"}
	if !reflect.DeepEqual(got.Detail.Actors[0], want) || got.Detail.FieldSources["actors"] != "avmoo" {
		t.Fatalf("merged actor=%+v sources=%+v", got.Detail.Actors[0], got.Detail.FieldSources)
	}
}

func TestMergeKeepsActorIdentityThatAlreadyHasAnAvatar(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Actors = []domain.Actor{{
		Provider: "fanza", ID: "fanza-actor", Name: "Shared Actor",
		Avatar: "https://pics.dmm.co.jp/avatar.jpg",
	}}
	catalogue := completeFixture("avmoo", "ABP-123")
	catalogue.Detail.Actors = []domain.Actor{{
		Provider: "avmoo", ID: "avmoo-actor", Name: "Shared Actor",
		Avatar: "https://file.netcdn.space/avatar/shared.jpg",
	}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Actors) != 1 || got.Detail.Actors[0].Provider != "fanza" ||
		got.Detail.Actors[0].Avatar != "https://pics.dmm.co.jp/avatar.jpg" {
		t.Fatalf("actors=%+v", got.Detail.Actors)
	}
}

// Sources spell the same actress with or without a space between family and
// given name; merge must use the actor catalog's key so she appears once.
func TestMergeFoldsActorSpellingsThatDifferOnlyByWhitespace(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Actors = []domain.Actor{{Provider: "fanza", ID: "1061586", Name: "森日向子"}}
	catalogue := completeFixture("avmoo", "ABP-123")
	catalogue.Detail.Actors = []domain.Actor{{Provider: "avmoo", ID: "njeypjk", Name: "森日　向子"}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Actors) != 1 || got.Detail.Actors[0].Provider != "fanza" {
		t.Fatalf("actors=%+v", got.Detail.Actors)
	}
}

// avwho's confirmed cast must match actor spellings that differ only by
// whitespace, instead of dropping the actress.
func TestConfirmedActorsIgnoresWhitespaceDifferences(t *testing.T) {
	actors := []domain.Actor{
		{Provider: "fanza", ID: "1", Name: "松永 さな", Gender: "female"},
		{Provider: "fanza", ID: "2", Name: "黒人", Gender: "male"},
	}
	got := confirmedActors(actors, []string{"松永さな"})
	if len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("confirmed actors=%+v", got)
	}
}

// A FANZA actress id is a DMM id shared with r18.dev that bridges actor
// profiles and follows, so merge keeps it even when another source has the
// avatar FANZA lacks.
func TestMergeKeepsSharedActorIDOverAnotherSourcesAvatar(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Actors = []domain.Actor{{Provider: "fanza", ID: "1030262", Name: "三上悠亜", Gender: "female"}}
	catalogue := completeFixture("javbus", "ABP-123")
	catalogue.Detail.Actors = []domain.Actor{{
		Provider: "javbus", ID: "okq", Name: "三上悠亜",
		Avatar: "https://www.javbus.com/pics/actress/okq_a.jpg",
	}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	want := domain.Actor{Provider: "fanza", ID: "1030262", Name: "三上悠亜", Gender: "female"}
	if len(got.Detail.Actors) != 1 || !reflect.DeepEqual(got.Detail.Actors[0], want) ||
		got.Detail.FieldSources["actors"] != "fanza" {
		t.Fatalf("actors=%+v sources=%+v", got.Detail.Actors, got.Detail.FieldSources)
	}
}

// The cast is maintained for actresses only: male performers are dropped even
// when their source has the only avatar, and no matter which source answers.
func TestMergeDropsMalePerformers(t *testing.T) {
	official := completeFixture("fanza", "ABP-123")
	official.Detail.Actors = []domain.Actor{
		{Provider: "fanza", ID: "1", Name: "松永さな", Gender: "female"},
		{Provider: "fanza", ID: "5001", Name: "男優", Gender: "male"},
	}
	catalogue := completeFixture("javdb", "ABP-123")
	catalogue.Detail.Actors = []domain.Actor{{
		Provider: "javdb", ID: "m1", Name: "男優", Gender: "male",
		Avatar: "https://c0.jdbstatic.com/actress/m1.jpg",
	}}
	got := mergeForTest([]domain.MovieMetadata{official, catalogue})
	if len(got.Detail.Actors) != 1 || got.Detail.Actors[0].Name != "松永さな" {
		t.Fatalf("actors=%+v", got.Detail.Actors)
	}
	if len(got.MaleActors) != 2 {
		t.Fatalf("male actors=%+v, want both dropped performers", got.MaleActors)
	}
}
