package library

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestIncrementalScanSkipsIndexedDirectoriesAndFindsNewOnes(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })

	entries := map[string][]pan.File{
		source.Directory.ID: {
			{ID: "dir-a", Name: "ABC-001", IsDirectory: true},
			{ID: "dir-b", Name: "ABC-002", IsDirectory: true},
		},
		"dir-a": {{ID: "video-a", ParentID: "dir-a", Name: "ABC-001.mp4", Size: domain.MinVideoSize, SHA1: "a"}},
		"dir-b": {{ID: "video-b", ParentID: "dir-b", Name: "ABC-002.mp4", Size: domain.MinVideoSize, SHA1: "b"}},
	}
	calls := make(map[string]int)
	client := stubOf(t, lib.drive)
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		calls[id]++
		if offset != 0 {
			t.Errorf("unexpected offset %d for directory %s", offset, id)
		}
		files := entries[id]
		return pan.FilePage{
			Files: files, Total: len(files),
			Path: []pan.Directory{{ID: source.Directory.ID}},
		}, nil
	}

	runScan := func(payload domain.ScanPayload) int {
		body, err := tasks.EncodePayload(payload)
		if err != nil {
			t.Fatal(err)
		}
		job, err := lib.database.Task.Create().SetType("scan").SetPayload(body).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := lib.Scan(ctx, tasks.Job{ID: job.ID, Payload: job.Payload}); err != nil {
			t.Fatal(err)
		}
		return job.ID
	}

	runScan(domain.ScanPayload{Source: source})
	if calls[source.Directory.ID] != 1 || calls["dir-a"] != 1 || calls["dir-b"] != 1 || len(calls) != 3 {
		t.Fatalf("full scan calls = %#v, want root and every movie directory", calls)
	}
	if got := lib.database.File.Query().CountX(ctx); got != 2 {
		t.Fatalf("full scan indexed %d files, want 2", got)
	}

	calls = make(map[string]int)
	incrementalID := runScan(domain.ScanPayload{Source: source, Incremental: true})
	if calls[source.Directory.ID] != 1 || len(calls) != 1 {
		t.Fatalf("incremental scan calls = %#v, want only the root directory", calls)
	}
	if got := lib.database.File.Query().CountX(ctx); got != 2 {
		t.Fatalf("incremental scan kept %d files, want 2", got)
	}
	record, err := lib.database.Task.Get(ctx, incrementalID)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Scan.DirectoriesSkipped != 2 {
		t.Fatalf("directories skipped = %d, want 2", progress.Scan.DirectoriesSkipped)
	}

	entries[source.Directory.ID] = append(entries[source.Directory.ID],
		pan.File{ID: "dir-c", Name: "ABC-003", IsDirectory: true})
	entries["dir-c"] = []pan.File{{ID: "video-c", ParentID: "dir-c", Name: "ABC-003.mp4", Size: domain.MinVideoSize, SHA1: "c"}}
	calls = make(map[string]int)
	runScan(domain.ScanPayload{Source: source, Incremental: true})
	if calls[source.Directory.ID] != 1 || calls["dir-c"] != 1 || len(calls) != 2 {
		t.Fatalf("incremental scan calls = %#v, want root and the new directory", calls)
	}
	if got := lib.database.File.Query().CountX(ctx); got != 3 {
		t.Fatalf("incremental scan indexed %d files, want 3", got)
	}
}

func TestFullScanResetsIncrementalCheckpointWhenReusingQueuedTask(t *testing.T) {
	lib, queued, payload := libraryFixture(t)
	ctx := t.Context()
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })
	old := domain.ScanPayload{
		Source: payload.Source, Incremental: true, ScanID: "old-scan",
		Scan: domain.ScanProgress{Stage: "scanning", DirectoriesScanned: 3},
	}
	if err := scan.SaveScanCheckpoint(ctx, lib.database, queued.ID, old, []scan.Directory{{ID: "old", Path: "/Movies/old"}}); err != nil {
		t.Fatal(err)
	}
	full, err := lib.EnqueueScan(ctx, payload.Source)
	if err != nil {
		t.Fatal(err)
	}
	record, err := lib.database.Task.Get(ctx, full.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Incremental || updated.ScanID != "" ||
		updated.Scan.Stage != "queued" || updated.Scan.DirectoriesScanned != 0 {
		t.Fatalf("full scan reused stale incremental progress: %+v", updated)
	}
	var listed []string
	stubOf(t, lib.drive).list = func(_ context.Context, _, directoryID string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			return pan.FilePage{}, nil
		}
		listed = append(listed, directoryID)
		return pan.FilePage{Path: []pan.Directory{{ID: payload.Source.Directory.ID}}}, nil
	}
	if err := lib.Scan(ctx, tasks.Job{ID: record.ID, Payload: record.Payload}); err != nil {
		t.Fatal(err)
	}
	remaining, err := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0] != payload.Source.Directory.ID || len(remaining) != 0 {
		t.Fatalf("full scan resumed stale checkpoint: listed=%v remaining=%+v", listed, remaining)
	}
}

func TestIncrementalScanRetainsNestedFilesInSkippedDirectory(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(export.Config{}), func(context.Context) error { return nil })

	entries := map[string][]pan.File{
		source.Directory.ID: {
			{ID: "dir-a", Name: "ABC-001", IsDirectory: true},
		},
		"dir-a": {
			{ID: "video-a", ParentID: "dir-a", Name: "ABC-001.mp4", Size: domain.MinVideoSize, SHA1: "a"},
			{ID: "dir-sub", Name: "Sub", IsDirectory: true},
		},
		"dir-sub": {
			{ID: "video-b", ParentID: "dir-sub", Name: "ABC-002.mp4", Size: domain.MinVideoSize, SHA1: "b"},
		},
	}
	client := stubOf(t, lib.drive)
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			t.Errorf("unexpected offset %d for directory %s", offset, id)
		}
		files := entries[id]
		return pan.FilePage{Files: files, Total: len(files), Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
	}
	runScan := func(payload domain.ScanPayload) {
		body, err := tasks.EncodePayload(payload)
		if err != nil {
			t.Fatal(err)
		}
		job, err := lib.database.Task.Create().SetType("scan").SetPayload(body).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := lib.Scan(ctx, tasks.Job{ID: job.ID, Payload: job.Payload}); err != nil {
			t.Fatal(err)
		}
	}

	runScan(domain.ScanPayload{Source: source})
	if got := lib.database.File.Query().CountX(ctx); got != 2 {
		t.Fatalf("full scan indexed %d files, want 2", got)
	}
	runScan(domain.ScanPayload{Source: source, Incremental: true})
	if got := lib.database.File.Query().CountX(ctx); got != 2 {
		t.Fatalf("incremental scan deleted nested file, got %d files", got)
	}
}
