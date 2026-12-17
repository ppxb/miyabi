package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestLocalScanPauseSavesProgressAndResumes(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	queue := tasks.NewService(store.Client, tasks.NewRegistry())
	root := t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: root})
	lib := New(store.Client, nil, queue, nil, Options{ExportManager: mgr})
	queue.Registry().Register(tasks.NewHandler(tasks.KindScan, lib.Scan, lib.Finished))
	if err := os.WriteFile(filepath.Join(root, "ABC-123.strm"), []byte("https://example.com/video"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := lib.StartLocalSourceScanMode(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	record := store.Client.Task.GetX(ctx, info.ID)
	if err := lib.tasks.SetLibraryPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: record.ID, Payload: record.Payload}); !errors.Is(err, tasks.ErrPaused) {
		t.Fatalf("paused scan error = %v, want ErrPaused", err)
	}
	saved := store.Client.Task.GetX(ctx, record.ID)
	payload, err := tasks.DecodePayload[domain.ScanPayload](saved.Payload)
	if err != nil || payload.Scan.Stage != "scanning" || payload.Scan.CurrentPath != payload.Source.Directory.ID {
		t.Fatalf("paused payload = %+v err=%v", payload, err)
	}
	if store.Client.Movie.Query().Where(movie.CodeEQ("ABC-123")).ExistX(ctx) {
		t.Fatal("paused scan imported files before checkpoint")
	}
	if err := lib.tasks.SetLibraryPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: saved.ID, Payload: saved.Payload}); err != nil {
		t.Fatal(err)
	}
	if !store.Client.Movie.Query().Where(movie.CodeEQ("ABC-123")).ExistX(ctx) {
		t.Fatal("resumed scan did not import the local movie")
	}
}

func TestStartRebuildPassesRebuildToLocalSources(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	root := t.TempDir()
	lib.localSources = func(context.Context) ([]domain.LocalScanTarget, error) {
		return []domain.LocalScanTarget{{Path: root, MetadataOnly: true}}, nil
	}
	info, err := lib.StartRebuild(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Source.AccountID != domain.LocalAccountID {
		t.Fatalf("first queued rebuild source = %+v, want local", info.Source)
	}
	payload, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, info.ID).Payload)
	if err != nil || !payload.Rebuild || !payload.MetadataOnly || payload.Incremental || payload.Source.AccountID != domain.LocalAccountID {
		t.Fatalf("local rebuild payload = %+v err=%v", payload, err)
	}
}
