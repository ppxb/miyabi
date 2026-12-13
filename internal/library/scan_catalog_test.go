package library

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestCatalogScanRecognizesNestedIndexedFile(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })

	film := lib.database.Movie.Create().SetCode("ABC-001").SaveX(ctx)
	lib.database.File.Create().SetFileID("video-a").SetName("ABC-001.mp4").SetSize(domain.MinVideoSize).
		SetParentID("dir-sub").SetAccountID(source.AccountID).SetRootID(source.Directory.ID).
		SetPath("/Movies/ABC-001/Sub/ABC-001.mp4").SetMovieID(film.ID).ExecX(ctx)
	folderCalls := 0
	client := stubOf(t, lib.drive)
	client.list = func(_ context.Context, _, id string, _ int, _ int) (pan.FilePage, error) {
		if id == source.Directory.ID {
			return pan.FilePage{
				Files: []pan.File{{ID: "dir-a", Name: "ABC-001", IsDirectory: true}},
				Total: 1,
				Path:  []pan.Directory{{ID: source.Directory.ID}},
			}, nil
		}
		folderCalls++
		return pan.FilePage{}, nil
	}
	info, err := lib.StartScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: record.ID, Payload: record.Payload}); err != nil {
		t.Fatal(err)
	}
	if folderCalls != 0 {
		t.Fatalf("folder was listed %d times; nested indexed file should be recognized", folderCalls)
	}
	if got := lib.database.File.Query().Where(file.IsFolderEQ(true)).CountX(ctx); got != 0 {
		t.Fatalf("folder placeholder count = %d, want 0", got)
	}
}

func TestEnqueueCatalogSyncKeepsIncrementalMode(t *testing.T) {
	lib, _, payload := libraryFixture(t)
	info, err := lib.EnqueueCatalogSync(t.Context(), payload.Source, task.StatusQueued, task.StatusRunning)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(t.Context(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !got.FolderCatalog || !got.Incremental {
		t.Fatalf("catalog sync payload = %+v, want folder catalog + incremental", got)
	}
}

func TestEnqueueFreshScanUsesFolderCatalogMode(t *testing.T) {
	lib, _, payload := libraryFixture(t)
	info, err := lib.EnqueueFreshScan(t.Context(), payload.Source)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(t.Context(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !got.FolderCatalog {
		t.Fatalf("fresh scan payload = %+v, want folder catalog", got)
	}
}

func TestCatalogScanListsFolderWhenNameHasNoCode(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })

	client := stubOf(t, lib.drive)
	folderCalls := 0
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			t.Fatalf("unexpected offset %d for %s", offset, id)
		}
		if id == source.Directory.ID {
			return pan.FilePage{
				Files: []pan.File{{ID: "dir-a", Name: "Some Release", IsDirectory: true}},
				Total: 1,
				Path:  []pan.Directory{{ID: source.Directory.ID}},
			}, nil
		}
		folderCalls++
		return pan.FilePage{
			Files: []pan.File{{ID: "video-a", ParentID: "dir-a", Name: "ABC-123.mp4", Size: domain.MinVideoSize, PickCode: "pick-a", SHA1: "sha-a"}},
			Total: 1,
			Path:  []pan.Directory{{ID: source.Directory.ID}, {ID: "dir-a"}},
		}, nil
	}

	info, err := lib.StartScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: record.ID, Payload: record.Payload}); err != nil {
		t.Fatal(err)
	}
	if folderCalls != 1 {
		t.Fatalf("unparseable folder listed %d times, want 1", folderCalls)
	}
	if got := lib.database.File.Query().Where(file.FileIDEQ("video-a"), file.IsFolderEQ(false)).CountX(ctx); got != 1 {
		t.Fatalf("video-a indexed %d times, want 1", got)
	}
	if got := lib.database.File.Query().Where(file.IsFolderEQ(true)).CountX(ctx); got != 0 {
		t.Fatalf("unexpected folder placeholders: %d", got)
	}
}

func TestStartRebuildUsesFolderCatalogMode(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	info, err := lib.StartRebuild(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(t.Context(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !payload.Rebuild || !payload.FolderCatalog {
		t.Fatalf("rebuild payload = %+v, want rebuild + folder catalog", payload)
	}
}

func TestCatalogScanDefersMovieFolderContents(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	// Both the placeholder and the video returned by the listing collide.
	other := lib.database.Movie.Create().SetCode("OTHER-002").SaveX(ctx)
	for _, id := range []string{"dir-a", "video-a"} {
		lib.database.File.Create().SetAccountID("other").SetRootID(source.Directory.ID).
			SetFileID(id).SetIsFolder(id == "dir-a").SetMovieID(other.ID).SetName("other").SetSize(0).ExecX(ctx)
	}
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })

	client := stubOf(t, lib.drive)
	folderCalls := 0
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			t.Fatalf("unexpected offset %d for %s", offset, id)
		}
		if id == source.Directory.ID {
			return pan.FilePage{
				Files: []pan.File{{ID: "dir-a", Name: "ABC-001", IsDirectory: true}},
				Total: 1,
				Path:  []pan.Directory{{ID: source.Directory.ID}},
			}, nil
		}
		folderCalls++
		return pan.FilePage{
			Files: []pan.File{{ID: "video-a", ParentID: "dir-a", Name: "ABC-001.mp4", Size: domain.MinVideoSize, PickCode: "pick-a", SHA1: "sha-a"}},
			Total: 1,
			Path:  []pan.Directory{{ID: source.Directory.ID}, {ID: "dir-a"}},
		}, nil
	}

	info, err := lib.StartScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: record.ID, Payload: record.Payload}); err != nil {
		t.Fatal(err)
	}
	// The placeholder is a committed library change; listing caches keyed on
	// the library revision must refresh even though cloud scans only publish
	// progress notifications elsewhere.
	if got := lib.tasks.Revisions().Library; got != 1 {
		t.Fatalf("library revision = %d, want 1 after folder placeholder", got)
	}
	if folderCalls != 0 {
		t.Fatalf("catalog scan listed %d movie folders; want 0", folderCalls)
	}
	current := lib.database.File.Query().Where(file.AccountIDEQ(source.AccountID))
	placeholder := current.Clone().Where(file.IsFolderEQ(true)).OnlyX(ctx)
	film := placeholder.QueryMovie().OnlyX(ctx)
	if film.Code != "ABC-001" {
		t.Fatalf("movie code = %q, want ABC-001", film.Code)
	}
	if placeholder.FileID != "dir-a" || placeholder.MovieID == nil || *placeholder.MovieID != film.ID {
		t.Fatalf("folder placeholder = %+v", placeholder)
	}
	if got := current.Clone().Where(file.IsFolderEQ(false)).CountX(ctx); got != 0 {
		t.Fatalf("catalog scan indexed %d real files; want 0", got)
	}

	sess, err := lib.drive.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := drive.ResolveFolder(ctx, sess, source, film.ID, placeholder); err != nil {
		t.Fatal(err)
	}
	if folderCalls != 1 {
		t.Fatalf("folder resolution calls = %d, want 1", folderCalls)
	}
	actual := lib.database.File.Query().Where(file.AccountIDEQ(source.AccountID), file.FileIDEQ("video-a")).OnlyX(ctx)
	if actual.IsFolder || actual.MovieID == nil || *actual.MovieID != film.ID {
		t.Fatalf("resolved video = %+v", actual)
	}
	if got := lib.database.File.Query().Where(file.AccountIDEQ(source.AccountID), file.IsFolderEQ(true)).CountX(ctx); got != 0 {
		t.Fatalf("%d folder placeholders remain after resolution", got)
	}
	if got := lib.database.File.Query().Where(file.AccountIDEQ("other"), file.MovieIDEQ(other.ID)).CountX(ctx); got != 2 {
		t.Fatal("folder resolution changed another account's records")
	}
}

func TestEmptyFolderResolutionExpiresOnRescan(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	sess, err := lib.drive.OpenSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	stubOf(t, lib.drive).list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		calls++
		return pan.FilePage{Path: []pan.Directory{{ID: source.Directory.ID}, {ID: "folder"}}}, nil
	}
	movie := lib.database.Movie.Create().SetCode("ABC-001").SaveX(ctx)
	folder := lib.database.File.Create().SetFileID("folder").SetIsFolder(true).SetName("ABC-001").SetSize(0).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovieID(movie.ID).SetPath("/Movies/ABC-001").SaveX(ctx)
	for _, scan := range []string{"first", "first", "second"} {
		folder.ScanID = scan
		if _, err := drive.ResolveFolder(ctx, sess, source, movie.ID, folder); domain.KindOf(err) != domain.KindNotFound {
			t.Fatalf("expected empty folder, got %v", err)
		}
	}
	if calls != 2 {
		t.Fatalf("folder listings = %d, want 2", calls)
	}
}
