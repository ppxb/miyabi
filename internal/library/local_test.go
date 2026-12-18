package library

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestLocalScanRemovesDeletedFilesThroughTheTaskFlow(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := tasks.NewRegistry()
	queue := tasks.NewService(store.Client, registry)
	root := t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: root})
	lib := New(store.Client, nil, queue, nil, Options{ExportManager: mgr})
	registry.Register(tasks.NewHandler(tasks.KindScan, lib.Scan, lib.Finished))
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runScan := func() {
		t.Helper()
		if _, err := lib.startLocalScan(ctx); err != nil {
			t.Fatal(err)
		}
		job, err := queue.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
		if err != nil || job == nil {
			t.Fatalf("claim: %v %v", job, err)
		}
		if err := lib.Scan(ctx, *job); err != nil {
			t.Fatal(err)
		}
		if err := queue.Queue().Finish(ctx, job.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	write("ABC-123.strm", "https://example.com/video")
	write("DEF-456.strm", "https://example.com/other")
	runScan()
	if count := store.Client.File.Query().CountX(ctx); count != 2 {
		t.Fatalf("imported files: %d", count)
	}
	if err := os.Remove(filepath.Join(root, "ABC-123.strm")); err != nil {
		t.Fatal(err)
	}
	runScan()
	if count := store.Client.File.Query().CountX(ctx); count != 1 {
		t.Fatalf("deleted file row survived the scan: %d", count)
	}
	if store.Client.Movie.Query().Where(movie.CodeEQ("ABC-123")).ExistX(ctx) {
		t.Fatal("movie without files survived the scan")
	}
	latest := store.Client.Task.Query().Order(ent.Desc(task.FieldID)).FirstX(ctx)
	payload, err := tasks.DecodePayload[domain.ScanPayload](latest.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if payload.Scan.RemovedFiles != 1 || payload.Scan.RemovedMovies != 1 {
		t.Fatalf("scan progress removals = %d files, %d movies, want 1 and 1", payload.Scan.RemovedFiles, payload.Scan.RemovedMovies)
	}
}

func TestLocalScanPublishesOneLibraryRevision(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := tasks.NewRegistry()
	queue := tasks.NewService(store.Client, registry)
	root := t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: root})
	lib := New(store.Client, nil, queue, nil, Options{ExportManager: mgr})
	registry.Register(tasks.NewHandler(tasks.KindScan, lib.Scan, lib.Finished))
	if err := os.WriteFile(filepath.Join(root, "ABC-123.strm"), []byte("https://example.com/video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.startLocalScan(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := queue.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
	if err != nil || job == nil {
		t.Fatalf("claim: %v %v", job, err)
	}
	before := queue.Revisions().Library
	if err := lib.Scan(ctx, *job); err != nil {
		t.Fatal(err)
	}
	if got := queue.Revisions().Library; got != before+1 {
		t.Fatalf("library revision after scan = %d, want %d", got, before+1)
	}
	if err := queue.Queue().Finish(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := queue.Revisions().Library; got != before+1 {
		t.Fatalf("library revision after finish = %d, want %d", got, before+1)
	}
}

func TestLocalMetadataModeSkipsReferencesToOtherRoots(t *testing.T) {
	lib, queued, _ := libraryFixture(t)
	ctx := t.Context()
	film := lib.database.Movie.Create().SetCode("LOC-001").SetScrapeStatus(movie.ScrapeStatusPending).SaveX(ctx)
	lib.database.File.Create().SetFileID("local-video").SetName("LOC-001.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(t.TempDir()).SetMovieID(film.ID).ExecX(ctx)
	payload := domain.ScanPayload{Source: domain.LibrarySource{
		AccountID: domain.LocalAccountID, Directory: domain.LibraryDirectory{ID: t.TempDir()},
	}}
	for _, metadataOnly := range []bool{true, false} {
		payload.MetadataOnly = metadataOnly
		if err := lib.applyLocalMetadataMode(ctx, queued.ID, payload, []int{film.ID}); err != nil {
			t.Fatal(err)
		}
		if lib.database.Movie.GetX(ctx, film.ID).ScrapeStatus != movie.ScrapeStatusPending || len(scrapePayloadsByMovie(t, lib)) != 0 {
			t.Fatalf("another root changed the movie, metadataOnly=%t", metadataOnly)
		}
	}
}

func TestLocalScanWorkflow(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := tasks.NewRegistry()
	queue := tasks.NewService(store.Client, registry)
	root := t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: root})
	lib := New(store.Client, nil, queue, nil, Options{ExportManager: mgr})
	registry.Register(tasks.NewHandler(tasks.KindScan, lib.Scan, lib.Finished))
	if err := os.WriteFile(filepath.Join(root, "ABC-123.strm"), []byte("https://example.com/video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := lib.ScheduleLocalScan(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := lib.startLocalScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count := store.Client.Task.Query().CountX(ctx); count != 1 {
		t.Fatalf("duplicate tasks: %d", count)
	}
	if count := store.Client.Movie.Query().CountX(ctx); count != 0 {
		t.Fatalf("import ran before claim: %d", count)
	}
	job, err := queue.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
	if err != nil || job == nil {
		t.Fatalf("claim: %v %v", job, err)
	}
	if err := lib.Scan(ctx, *job); err != nil {
		t.Fatal(err)
	}
	if err := queue.Queue().Finish(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}
	listed, err := lib.ListTasks(ctx)
	if err != nil || len(listed) != 1 || listed[0].Status != "done" || listed[0].Scan.VideoFiles != 1 {
		t.Fatalf("tasks: %+v %v", listed, err)
	}
	if count := store.Client.Movie.Query().CountX(ctx); count != 1 {
		t.Fatalf("imported movies: %d", count)
	}

	// Local retries work without a 115 login and retain the original task ID.
	store.Client.Task.UpdateOneID(info.ID).SetStatus(task.StatusFailed).ExecX(ctx)
	retried, err := lib.RetryTask(ctx, info.ID)
	if err != nil || retried.ID != info.ID || retried.Status != "queued" {
		t.Fatalf("retry: %+v %v", retried, err)
	}
	job, err = queue.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
	if err != nil || job == nil {
		t.Fatalf("claim retry: %v", err)
	}
	if err := lib.Scan(ctx, *job); err != nil {
		t.Fatal(err)
	}
	if count := store.Client.File.Query().CountX(ctx); count != 1 {
		t.Fatalf("rescan duplicated files: %d", count)
	}
	if err := queue.Queue().Finish(ctx, job.ID, nil); err != nil {
		t.Fatal(err)
	}

	// A queued scan cannot read an old directory after configuration changes.
	old, err := lib.startLocalScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldJob, err := queue.Queue().Claim(ctx, []tasks.Kind{tasks.KindScan})
	if err != nil || oldJob == nil {
		t.Fatalf("claim old: %v", err)
	}
	mgr.Set(export.Config{EmbyDir: t.TempDir()})
	if err := lib.Scan(ctx, *oldJob); err == nil {
		t.Fatal("scanned stale directory")
	}
	store.Client.Task.UpdateOneID(old.ID).SetStatus(task.StatusFailed).ExecX(ctx)
	if _, err := lib.RetryTask(ctx, old.ID); err == nil {
		t.Fatal("retried stale directory")
	}
	current, err := lib.startLocalScan(ctx)
	if err != nil || current.Source.Directory.ID == old.Source.Directory.ID {
		t.Fatalf("stale config: %+v %v", current, err)
	}

	mgr.Set(export.Config{EmbyDir: filepath.Join(t.TempDir(), "not-created")})
	if err := lib.ScheduleLocalScan(ctx); err != nil {
		t.Fatalf("fresh install: %v", err)
	}
}
