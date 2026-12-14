package movieflags

import (
	"context"
	"slices"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
)

func TestLoadDerivesSourceAndFileFlags(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	film := store.Client.Movie.Create().SetCode("ABP-001").SaveX(ctx)
	store.Client.File.Create().SetFileID("f1").SetName("ABP-001-UC.mp4").SetSize(1).
		SetAccountID("account").SetRootID("root").SetMovieID(film.ID).ExecX(ctx)
	store.Client.File.Create().SetFileID("f3").SetName("ABP-001.mp4").SetSize(2).
		SetAccountID("second").SetRootID("root2").SetMovieID(film.ID).ExecX(ctx)
	store.Client.File.Create().SetFileID("f2").SetName("ABP-001-UC 破解.mp4").SetSize(1).
		SetAccountID("account").SetRootID("old").SetMovieID(film.ID).ExecX(ctx)

	providers := map[string]string{"account": "guangya", "second": "115"}
	mounted := map[[2]string]bool{{"account", "root"}: true, {"second", "root2"}: true}
	flags, err := Load(ctx, store.Client, []int{film.ID}, providers, mounted)
	if err != nil {
		t.Fatal(err)
	}
	if flags.Source[film.ID] != "guangya" || !slices.Equal(flags.Sources[film.ID], []string{"115", "guangya"}) ||
		!flags.HasSubtitle[film.ID] || !flags.HasUncensored[film.ID] {
		t.Fatalf("flags = %+v", flags)
	}
	if flags.HasCracked[film.ID] {
		t.Fatal("unexpected cracked flag")
	}

	flags, err = Load(ctx, store.Client, []int{film.ID}, providers, nil)
	if err != nil || flags.Source[film.ID] != "" || len(flags.Sources[film.ID]) != 0 ||
		flags.HasSubtitle[film.ID] || flags.HasUncensored[film.ID] || flags.HasCracked[film.ID] {
		t.Fatalf("unmounted source = %+v, %v", flags, err)
	}
}

func TestLoadLocalFileFlags(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	film := store.Client.Movie.Create().SetCode("ABP-002").SaveX(ctx)
	store.Client.File.Create().SetFileID("local").SetName("ABP-002-UC 破解.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetMovieID(film.ID).ExecX(ctx)
	flags, err := Load(ctx, store.Client, []int{film.ID}, nil, nil)
	if err != nil || flags.Source[film.ID] != "" || len(flags.Sources[film.ID]) != 0 ||
		!flags.HasSubtitle[film.ID] || !flags.HasUncensored[film.ID] || !flags.HasCracked[film.ID] {
		t.Fatalf("local flags = %+v, %v", flags, err)
	}
}

func TestLoadSubtitleLanguage(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, test := range []struct {
		code, name, language string
		want                 bool
	}{
		{"ABP-001", "ABP-001.srt", "zh-CN", true},
		{"ABP-002", "ABP-002.ass", "zh-TW", true},
		{"ABP-003", "ABP-003.chs.srt", "en", false},
		{"ABP-004", "ABP-004.cht.ass", "ja", false},
		{"ABP-005", "ABP-005.chs.srt", "", true},
		{"ABP-006", "ABP-006.srt", "", false},
		{"ABP-007", "ABP-007-C.srt", "", true},
	} {
		film := store.Client.Movie.Create().SetCode(test.code).SaveX(ctx)
		store.Client.Subtitle.Create().SetMovieID(film.ID).SetName(test.name).SetLanguage(test.language).ExecX(ctx)
		flags, err := Load(ctx, store.Client, []int{film.ID}, nil, nil)
		if err != nil || flags.HasSubtitle[film.ID] != test.want {
			t.Errorf("%s (%q): HasSubtitle = %v, %v", test.name, test.language, flags.HasSubtitle[film.ID], err)
		}
	}
}
