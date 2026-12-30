package playback

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/predicate"
)

func TestWatchHistoryFollowsLibraryScope(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	visible := store.Client.Movie.Create().SetCode("VIS-001").SaveX(ctx)
	hidden := store.Client.Movie.Create().SetCode("HID-001").SaveX(ctx)
	store.Client.File.Create().SetFileID("f1").SetName("VIS-001.mp4").SetSize(1).
		SetAccountID("valid").SetRootID("root").SetMovieID(visible.ID).ExecX(ctx)
	store.Client.File.Create().SetFileID("f2").SetName("HID-001.mp4").SetSize(1).
		SetAccountID("invalid").SetRootID("root").SetMovieID(hidden.ID).ExecX(ctx)
	store.Client.PanAccount.Create().SetAccountID("valid").SetAccessToken("token").SaveX(ctx)
	store.Client.PanAccount.Create().SetAccountID("invalid").SaveX(ctx)
	store.Client.PanMount.Create().SetAccountID("valid").SetDirectoryID("root").SaveX(ctx)
	store.Client.PanMount.Create().SetAccountID("invalid").SetDirectoryID("root").SaveX(ctx)

	service := &Service{database: store.Client}
	service.SetFileScope(func(context.Context) (predicate.File, error) {
		return database.LibraryFiles(domain.LibrarySource{
			AccountID: "valid",
			Directory: domain.LibraryDirectory{ID: "root"},
		}), nil
	})
	if err := service.SaveProgress(ctx, visible.ID, domain.FileReference("valid", "f1"), 10, 100, nil); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProgress(ctx, hidden.ID, domain.FileReference("invalid", "f2"), 10, 100, nil); err != nil {
		t.Fatal(err)
	}
	page, err := service.History(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].MovieID != visible.ID {
		t.Fatalf("history = %+v", page)
	}
}

func TestWatchHistorySourceUsesMountedProvider(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	film := store.Client.Movie.Create().SetCode("ABP-002").SetTitle("Guangya").SaveX(ctx)
	store.Client.File.Create().SetFileID("f2").SetName("ABP-002.mp4").SetSize(1024).
		SetAccountID("200").SetRootID("20").SetMovieID(film.ID).ExecX(ctx)
	store.Client.PanAccount.Create().SetAccountID("200").SetProvider("guangya").SaveX(ctx)
	mount := store.Client.PanMount.Create().SetAccountID("200").SetProvider("guangya").
		SetDirectoryID("20").SaveX(ctx)

	service := &Service{database: store.Client}
	if err := service.SaveProgress(ctx, film.ID, "f2", 30, 100, nil); err != nil {
		t.Fatal(err)
	}
	page, err := service.History(ctx, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Source != "guangya" {
		t.Fatalf("history source = %+v, %v", page.Items, err)
	}

	// The badge follows the mounted source, matching the library card.
	store.Client.PanMount.DeleteOne(mount).ExecX(ctx)
	page, err = service.History(ctx, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Source != "" {
		t.Fatalf("unmounted history source = %+v, %v", page.Items, err)
	}
}

func TestWatchHistoryFollowsEveryMountOfAnAccount(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	film := store.Client.Movie.Create().SetCode("ABP-003").SetTitle("Two mounts").SaveX(ctx)
	for _, root := range []string{"20", "21"} {
		store.Client.File.Create().SetFileID("f-" + root).SetName("ABP-003.mp4").SetSize(1024).
			SetAccountID("200").SetRootID(root).SetMovieID(film.ID).ExecX(ctx)
		store.Client.PanMount.Create().SetAccountID("200").SetProvider("guangya").SetDirectoryID(root).SaveX(ctx)
	}
	store.Client.PanAccount.Create().SetAccountID("200").SetProvider("guangya").SaveX(ctx)

	service := &Service{database: store.Client}
	if err := service.SaveProgress(ctx, film.ID, "f-21", 30, 100, nil); err != nil {
		t.Fatal(err)
	}
	page, err := service.History(ctx, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Source != "guangya" {
		t.Fatalf("history source = %+v, %v", page.Items, err)
	}
}

func TestWatchHistoryScopesDuplicateFileIDs(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	film := store.Client.Movie.Create().SetCode("ABC-001").SaveX(ctx)
	for _, account := range []string{"a", "b", domain.LocalAccountID} {
		store.Client.File.Create().SetAccountID(account).SetFileID("same").SetMovieID(film.ID).
			SetName("video.mp4").SetPath(account).SetSize(1024).ExecX(ctx)
	}
	service := &Service{database: store.Client}
	ref := domain.FileReference("b", "same")
	if err := service.SaveProgress(ctx, film.ID, ref, 42, 60, nil); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProgress(ctx, film.ID, "same", 1, 60, nil); domain.KindOf(err) != domain.KindConflict {
		t.Fatalf("ambiguous progress write: %v", err)
	}
	resume, err := service.Resume(ctx, film.ID)
	if err != nil || resume == nil || resume.Position != 42 {
		t.Fatalf("lost original progress: %v", err)
	}
	rows := store.Client.File.Query().AllX(ctx)
	ordered, kept := playableFiles(rows, resume)
	if ordered[0].AccountID != "b" || resumeFor(ordered[0], kept) == nil || resumeFor(ordered[1], kept) != nil {
		t.Fatal("resume crossed accounts")
	}
	if _, kept := playableFiles(rows, &domain.WatchResume{FileID: "same"}); kept != nil {
		t.Fatal("ambiguous legacy resume selected an account")
	}
	for _, row := range rows {
		if row.AccountID != domain.LocalAccountID {
			continue
		}
		local, err := startLocalPlayback(row, row.Path, nil)
		if err != nil || local.Sources[0].Src != "/api/play-local/same" {
			t.Fatalf("local playback: %v", err)
		}
		if err := service.SaveProgress(ctx, film.ID, local.FileID, 30, 60, nil); err != nil {
			t.Fatal(err)
		}
		saved, err := service.Resume(ctx, film.ID)
		if err != nil || resumeFor(row, saved) == nil {
			t.Fatalf("local progress lost: %v", err)
		}
	}
}

func TestWatchHistorySaveResumeAndClear(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	film := store.Client.Movie.Create().SetCode("ABP-001").SetTitle("Title").SetRating(4.5).SaveX(ctx)
	store.Client.File.Create().SetFileID("f1").SetName("ABP-001.mp4").SetSize(1024).
		SetAccountID("100").SetRootID("10").SetMovieID(film.ID).ExecX(ctx)

	service := &Service{database: store.Client}
	if resume, err := service.Resume(ctx, film.ID); err != nil || resume != nil {
		t.Fatalf("initial resume = %+v, %v", resume, err)
	}
	if err := service.SaveProgress(ctx, film.ID, "f1", 120, 3600, &domain.PlaybackSettings{Rate: 2, Quality: "1080p"}); err != nil {
		t.Fatal(err)
	}
	resume, err := service.Resume(ctx, film.ID)
	if err != nil || resume == nil || resume.FileID != domain.FileReference("100", "f1") || resume.Position != 120 || resume.Duration != 3600 ||
		resume.Settings == nil || resume.Settings.Rate != 2 || resume.Settings.Quality != "1080p" {
		t.Fatalf("resume = %+v, %v", resume, err)
	}
	// Position is clamped to duration; a partial settings update (rate only)
	// must not clear the previously saved rendition.
	if err := service.SaveProgress(ctx, film.ID, "f1", 4000, 3600, &domain.PlaybackSettings{Rate: 1}); err != nil {
		t.Fatal(err)
	}
	resume, _ = service.Resume(ctx, film.ID)
	if resume == nil || resume.Position != 3600 {
		t.Fatalf("clamped resume = %+v", resume)
	}
	if resume.Settings == nil || resume.Settings.Rate != 1 || resume.Settings.Quality != "1080p" {
		t.Fatalf("partial update should merge, got %+v", resume.Settings)
	}
	// A nil settings save keeps the stored preferences untouched.
	if err := service.SaveProgress(ctx, film.ID, "f1", 4000, 3600, nil); err != nil {
		t.Fatal(err)
	}
	resume, _ = service.Resume(ctx, film.ID)
	if resume == nil || resume.Settings == nil || resume.Settings.Rate != 1 || resume.Settings.Quality != "1080p" {
		t.Fatalf("nil settings should preserve, got %+v", resume.Settings)
	}

	page, err := service.History(ctx, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].MovieID != film.ID {
		t.Fatalf("history = %+v, %v", page, err)
	}
	if page.Items[0].Title != "Title" || page.Items[0].Code != "ABP-001" || page.Items[0].Rating != 9 {
		t.Fatalf("history item = %+v", page.Items[0])
	}

	removed, err := service.ClearHistory(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("clear = %d, %v", removed, err)
	}
	if page, _ := service.History(ctx, 1); len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("history not cleared: %+v", page)
	}
}

func TestWatchHistoryDeletesOneRecord(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	keep := store.Client.Movie.Create().SetCode("ABP-010").SetTitle("Keep").SaveX(ctx)
	drop := store.Client.Movie.Create().SetCode("ABP-011").SetTitle("Drop").SaveX(ctx)
	store.Client.File.Create().SetFileID("f1").SetName("ABP-010.mp4").SetSize(1024).
		SetAccountID("100").SetRootID("10").SetMovieID(keep.ID).ExecX(ctx)
	store.Client.File.Create().SetFileID("f2").SetName("ABP-011.mp4").SetSize(1024).
		SetAccountID("100").SetRootID("10").SetMovieID(drop.ID).ExecX(ctx)

	service := &Service{database: store.Client}
	if err := service.SaveProgress(ctx, keep.ID, "f1", 30, 100, nil); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProgress(ctx, drop.ID, "f2", 40, 100, nil); err != nil {
		t.Fatal(err)
	}

	removed, err := service.DeleteHistory(ctx, drop.ID)
	if err != nil || removed != 1 {
		t.Fatalf("delete = %d, %v", removed, err)
	}
	if removed, err := service.DeleteHistory(ctx, drop.ID); err != nil || removed != 0 {
		t.Fatalf("repeat delete = %d, %v", removed, err)
	}
	if resume, err := service.Resume(ctx, drop.ID); err != nil || resume != nil {
		t.Fatalf("deleted resume = %+v, %v", resume, err)
	}
	page, err := service.History(ctx, 1)
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].MovieID != keep.ID {
		t.Fatalf("history after delete = %+v, %v", page, err)
	}
	if store.Client.Movie.GetX(ctx, drop.ID).Code != "ABP-011" {
		t.Fatal("deleting history removed the movie")
	}
}

func TestWatchHistoryPaginationReportsTotal(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var newestID int
	for i := range HistoryPageSize + 1 {
		film := store.Client.Movie.Create().SetCode(fmt.Sprintf("ABP-%03d", i)).SetTitle("Title").SaveX(ctx)
		newestID = film.ID
		store.Client.WatchHistory.Create().
			SetMovieID(film.ID).
			SetWatchedAt(base.Add(time.Duration(i) * time.Second)).
			SaveX(ctx)
	}

	service := &Service{database: store.Client}
	first, err := service.History(ctx, 1)
	if err != nil || len(first.Items) != HistoryPageSize || first.Total != HistoryPageSize+1 || first.Limit != HistoryPageSize {
		t.Fatalf("first page = %d items, total=%d, limit=%d, %v", len(first.Items), first.Total, first.Limit, err)
	}
	second, err := service.History(ctx, 2)
	if err != nil || len(second.Items) != 1 || second.Total != HistoryPageSize+1 || second.Limit != HistoryPageSize {
		t.Fatalf("second page = %d items, total=%d, limit=%d, %v", len(second.Items), second.Total, second.Limit, err)
	}

	// Deleting the newest movie must shrink the total with the list.
	store.Client.Movie.DeleteOneID(newestID).ExecX(ctx)
	exact, err := service.History(ctx, 1)
	if err != nil || len(exact.Items) != HistoryPageSize || exact.Total != HistoryPageSize || exact.Limit != HistoryPageSize {
		t.Fatalf("exact page = %d items, total=%d, limit=%d, %v", len(exact.Items), exact.Total, exact.Limit, err)
	}
}

func TestWatchHistoryRejectsOutOfOrderSnapshots(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	film := store.Client.Movie.Create().SetCode("ABP-013").SaveX(ctx)
	store.Client.File.Create().SetAccountID("100").SetFileID("f1").SetMovieID(film.ID).
		SetName("video.mp4").SetSize(1024).ExecX(ctx)
	service := &Service{database: store.Client}
	older := "01900000-0000-7000-8000-000000000001"
	newer := "01900000-0000-7001-8000-000000000001"
	save := func(generation string, sequence int64, position, rate float64) {
		t.Helper()
		err := service.SaveProgress(ctx, film.ID, "f1", position, 100, &domain.PlaybackSettings{Rate: rate},
			domain.PlaybackProgressVersion{Generation: generation, Sequence: sequence})
		if err != nil {
			t.Fatal(err)
		}
	}
	save(older, 1, 50, 1)
	// A later snapshot can represent a deliberate backwards seek.
	save(older, 3, 10, 2)
	accepted := store.Client.WatchHistory.Query().OnlyX(ctx)
	save(older, 2, 60, 1)
	save(older, 3, 70, 1)
	resume, err := service.Resume(ctx, film.ID)
	if err != nil || resume.Position != 10 || resume.Settings.Rate != 2 {
		t.Fatalf("late heartbeat overwrote final snapshot: %+v, %v", resume, err)
	}
	if record := store.Client.WatchHistory.Query().OnlyX(ctx); !record.WatchedAt.Equal(accepted.WatchedAt) {
		t.Fatal("ignored snapshot changed history ordering")
	}
	save(newer, 1, 20, 1.5)
	// Ordering is persisted; it survives service replacement and does not need
	// the released proxy playback session to remain in memory.
	service = &Service{database: store.Client}
	save(older, 100, 90, 1)
	if err := service.SaveProgress(ctx, film.ID, "f1", 95, 100, nil); err != nil {
		t.Fatal(err)
	}
	resume, err = service.Resume(ctx, film.ID)
	if err != nil || resume.Position != 20 || resume.Settings.Rate != 1.5 {
		t.Fatalf("old playback generation overwrote new one: %+v, %v", resume, err)
	}
}
