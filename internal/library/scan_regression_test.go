package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestScanPausesAtDirectoryCheckpointAndResumesRemainingWork(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	rootCalls, childCalls := 0, 0
	client.list = func(ctx context.Context, _, directoryID string, offset, limit int) (pan.FilePage, error) {
		if directoryID == source.Directory.ID {
			rootCalls++
			if err := lib.tasks.SetLibraryPaused(ctx, true); err != nil {
				return pan.FilePage{}, err
			}
			return pan.FilePage{Files: []pan.File{{ID: "child", Name: "Child", IsDirectory: true}}, Total: 1, Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
		}
		childCalls++
		return pan.FilePage{Path: []pan.Directory{{ID: source.Directory.ID}, {ID: "child"}}}, nil
	}
	job := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
	err := lib.Scan(ctx, tasks.Job{ID: job.ID, Payload: job.Payload})
	if !errors.Is(err, tasks.ErrPaused) || rootCalls != 1 || childCalls != 0 {
		t.Fatalf("pause ignored: %v calls=%d/%d", err, rootCalls, childCalls)
	}
	saved := lib.database.Task.GetX(ctx, job.ID)
	progress, decodeErr := tasks.DecodePayload[domain.ScanPayload](saved.Payload)
	pending, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, job.ID)
	if decodeErr != nil || loadErr != nil || progress.Scan.DirectoriesScanned != 1 || len(pending) != 1 {
		t.Fatalf("lost scan checkpoint: %+v pending=%+v err=%v/%v", progress, pending, decodeErr, loadErr)
	}
	if err := lib.tasks.SetLibraryPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: job.ID, Payload: saved.Payload}); err != nil {
		t.Fatal(err)
	}
	if rootCalls != 1 || childCalls != 1 {
		t.Fatalf("resumed already completed directories: %d/%d", rootCalls, childCalls)
	}
}

func TestScanThrottlesCheckpointWrites(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	children := emptyScanChildren(29)
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			return pan.FilePage{}, nil
		}
		if id == source.Directory.ID {
			return pan.FilePage{Files: children, Total: len(children), Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
		}
		return pan.FilePage{Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
	}
	saves := 0
	lib.database.Task.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if m, ok := mutation.(*ent.TaskMutation); ok {
				if raw, ok := m.Payload(); ok {
					if payload, err := tasks.DecodePayload[domain.ScanPayload](raw); err == nil && payload.Scan.Stage == "scanning" {
						saves++
					}
				}
			}
			return next.Mutate(ctx, mutation)
		})
	})
	checkpointSaves := 0
	lib.database.ScanCheckpoint.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if m, ok := mutation.(*ent.ScanCheckpointMutation); ok && m.Op() == ent.OpCreate {
				checkpointSaves++
			}
			return next.Mutate(ctx, mutation)
		})
	})
	queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
	if err := lib.Scan(ctx, tasks.Job{ID: queued.ID, Payload: queued.Payload}); err != nil {
		t.Fatal(err)
	}
	// 30 empty directories only checkpoint at indices 0 and 25.
	if saves != 2 || checkpointSaves != 2 {
		t.Fatalf("walk saved progress %d times and checkpoints %d times for %d directories", saves, checkpointSaves, len(children)+1)
	}
}

func TestScanCheckpointCountersMatchResumePoint(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	children := emptyScanChildren(29)
	// These videos sit past the second checkpoint (index 25), so their chunk
	// commits rewrite the payload while the checkpoint still points back.
	videos := map[string]string{"child-25": "ABP-001.mp4", "child-26": "ABP-002.mp4", "child-27": "ABP-003.mp4"}
	client.list = func(ctx context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if err := ctx.Err(); err != nil {
			return pan.FilePage{}, err
		}
		if offset != 0 {
			return pan.FilePage{}, nil
		}
		if id == source.Directory.ID {
			return pan.FilePage{Files: children, Total: len(children), Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
		}
		var files []pan.File
		if name, ok := videos[id]; ok {
			files = []pan.File{{ID: "video-" + id, ParentID: id, Name: name, Size: domain.MinVideoSize}}
		}
		return pan.FilePage{Files: files, Total: len(files), Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := false
	commits := 0
	committed := make(map[*ent.Tx]bool)
	lib.database.File.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			result, err := next.Mutate(ctx, mutation)
			if err != nil || stopped {
				return result, err
			}
			tx, txErr := mutation.(*ent.FileMutation).Tx()
			if txErr != nil {
				return result, err
			}
			// Abort right after the first file chunk following the second
			// checkpoint, as a crash in the throttle window would: only the
			// checkpoint's counters may persist.
			tx.OnCommit(func(next ent.Committer) ent.Committer {
				return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
					if commitErr := next.Commit(ctx, tx); commitErr != nil {
						return commitErr
					}
					if !committed[tx] {
						committed[tx] = true
						commits++
						if commits == 1 {
							stopped = true
							cancel()
						}
					}
					return nil
				})
			})
			return result, err
		})
	})
	queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
	if err := lib.Scan(interrupted, tasks.Job{ID: queued.ID, Payload: queued.Payload}); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan interruption: %v", err)
	}
	saved := lib.database.Task.GetX(ctx, queued.ID)
	before, err := tasks.DecodePayload[domain.ScanPayload](saved.Payload)
	pending, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if err != nil || loadErr != nil || len(pending) != 5 {
		t.Fatalf("restart context missing: %+v pending=%+v err=%v/%v", before, pending, err, loadErr)
	}
	// The persisted counters must belong to the checkpoint, not to the
	// directories whose chunks already committed.
	if before.Scan.DirectoriesScanned != 25 || before.Scan.FilesScanned != 0 || before.Scan.MatchedFiles != 0 {
		t.Fatalf("chunk commit outran the checkpoint: %+v", before.Scan)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: saved.ID, Payload: saved.Payload}); err != nil {
		t.Fatal(err)
	}
	after, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, queued.ID).Payload)
	if err != nil {
		t.Fatal(err)
	}
	if after.Scan.Stage != "done" || after.Scan.DirectoriesScanned != 30 || after.Scan.DirectoriesDiscovered != 30 ||
		after.Scan.FilesScanned != 3 || after.Scan.VideoFiles != 3 || after.Scan.MatchedFiles != 3 || after.Scan.Movies != 3 {
		t.Fatalf("resume double-counted the checkpoint window: %+v", after)
	}
	remaining, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if loadErr != nil || len(remaining) != 0 {
		t.Fatalf("checkpoint survived completed scan: %+v err=%v", remaining, loadErr)
	}
}

func emptyScanChildren(count int) []pan.File {
	children := make([]pan.File, count)
	for i := range children {
		children[i] = pan.File{ID: fmt.Sprintf("child-%d", i+1), Name: fmt.Sprintf("Child%d", i+1), IsDirectory: true}
	}
	return children
}

func TestScanResumesCanceledDirectoryAndPersistsAllChunks(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	entries := make([]pan.File, 205)
	for i := range entries {
		entries[i] = pan.File{ID: fmt.Sprintf("video-%d", i), ParentID: source.Directory.ID,
			Name: fmt.Sprintf("ABP-%03d.mp4", i+1), Size: domain.MinVideoSize}
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	stopOnSecondPage := true
	client.list = func(_ context.Context, _, directoryID string, offset, _ int) (pan.FilePage, error) {
		if directoryID != source.Directory.ID {
			t.Fatalf("unexpected directory %q", directoryID)
		}
		if stopOnSecondPage && offset == 100 {
			stopOnSecondPage = false
			cancel()
			return pan.FilePage{}, context.Canceled
		}
		end := min(offset+100, len(entries))
		return pan.FilePage{Files: entries[offset:end], Path: []pan.Directory{{ID: source.Directory.ID}},
			Total: len(entries), HasMore: new(end < len(entries))}, nil
	}
	queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
	if err := lib.Scan(interrupted, tasks.Job{ID: queued.ID, Payload: queued.Payload}); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan cancellation: %v", err)
	}
	if count := lib.database.File.Query().CountX(ctx); count != 0 {
		t.Fatalf("partial directory committed %d files", count)
	}
	queued = lib.database.Task.GetX(ctx, queued.ID)
	before, err := tasks.DecodePayload[domain.ScanPayload](queued.Payload)
	pending, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if err != nil || loadErr != nil || before.ScanID == "" || len(pending) == 0 {
		t.Fatalf("restart context missing: %+v pending=%+v err=%v/%v", before, pending, err, loadErr)
	}
	if err := lib.Scan(ctx, tasks.Job{ID: queued.ID, Payload: queued.Payload}); err != nil {
		t.Fatal(err)
	}
	after, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, queued.ID).Payload)
	if err != nil {
		t.Fatal(err)
	}
	remaining, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if after.ScanID != before.ScanID || loadErr != nil || len(remaining) != 0 || after.Scan.Stage != "done" ||
		after.Scan.FilesScanned != 205 || after.Scan.MatchedFiles != 205 || after.Scan.Movies != 205 || after.Scan.DirectoriesScanned != 1 {
		t.Fatalf("unexpected resumed progress: %+v checkpoint=%+v err=%v", after, remaining, loadErr)
	}
	if count := lib.database.File.Query().Where(file.ScanIDEQ(before.ScanID)).CountX(ctx); count != 205 {
		t.Fatalf("expected 205 files across all commit chunks, got %d", count)
	}
}

func TestScanResumesAfterCommittedChunkWithoutDoubleCounting(t *testing.T) {
	for _, stopAfter := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("chunk-%d", stopAfter), func(t *testing.T) {
			lib, client := panConcurrencyFixture(t)
			ctx := t.Context()
			source := firstMountedSource(t, lib.drive)
			entries := make([]pan.File, 205)
			for i := range entries {
				entries[i] = pan.File{ID: fmt.Sprintf("video-%d", i), ParentID: source.Directory.ID,
					Name: fmt.Sprintf("ABP-%03d.mp4", i+1), Size: domain.MinVideoSize}
			}
			entries[204].Name, entries[204].Size = "sample.mp4", 1
			oldMovie := lib.database.Movie.Create().SetCode("OLD-001").SaveX(ctx)
			lib.database.File.Create().SetFileID("video-0").SetName("OLD-001.mp4").SetSize(domain.MinVideoSize).
				SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovieID(oldMovie.ID).ExecX(ctx)
			// A child discovered in the interrupted directory must also survive recovery.
			entries = append(entries, pan.File{ID: "child", Name: "empty", IsDirectory: true})
			client.list = func(_ context.Context, _, directoryID string, offset, _ int) (pan.FilePage, error) {
				if directoryID == "child" {
					return pan.FilePage{Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
				}
				end := min(offset+100, len(entries))
				return pan.FilePage{Files: entries[offset:end], Path: []pan.Directory{{ID: source.Directory.ID}},
					Total: len(entries), HasMore: new(end < len(entries))}, nil
			}
			interrupted, cancel := context.WithCancel(ctx)
			defer cancel()
			commits := 0
			committed := make(map[*ent.Tx]bool)
			// Count committed file pages, not the checkpoint writes that share the
			// task payload transaction.
			lib.database.File.Use(func(next ent.Mutator) ent.Mutator {
				return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
					result, err := next.Mutate(ctx, mutation)
					if err == nil {
						if tx, txErr := mutation.(*ent.FileMutation).Tx(); txErr == nil {
							tx.OnCommit(func(next ent.Committer) ent.Committer {
								return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
									if err := next.Commit(ctx, tx); err != nil {
										return err
									}
									if !committed[tx] {
										committed[tx] = true
										commits++
										if commits == stopAfter {
											cancel()
										}
									}
									return nil
								})
							})
						}
					}
					return result, err
				})
			})
			queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
			if err := lib.Scan(interrupted, tasks.Job{ID: queued.ID, Payload: queued.Payload}); !errors.Is(err, context.Canceled) {
				t.Fatalf("scan cancellation: %v", err)
			}
			if count := lib.database.File.Query().CountX(ctx); count != min(stopAfter*100, 205) {
				t.Fatalf("committed file count = %d", count)
			}
			queued = lib.database.Task.GetX(ctx, queued.ID)
			before, err := tasks.DecodePayload[domain.ScanPayload](queued.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if err := lib.Scan(ctx, tasks.Job{ID: queued.ID, Payload: queued.Payload}); err != nil {
				t.Fatal(err)
			}
			after, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, queued.ID).Payload)
			if err != nil {
				t.Fatal(err)
			}
			remaining, loadErr := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
			if after.ScanID != before.ScanID || loadErr != nil || len(remaining) != 0 || after.Scan.Stage != "done" ||
				after.Scan.FilesScanned != 205 || after.Scan.VideoFiles != 205 || after.Scan.MatchedFiles != 204 ||
				after.Scan.UnmatchedFiles != 1 || after.Scan.RemovedMovies != 1 || after.Scan.Movies != 204 ||
				after.Scan.DirectoriesScanned != 2 || after.Scan.DirectoriesDiscovered != 2 {
				t.Fatalf("unexpected resumed progress: %+v checkpoint=%+v err=%v", after, remaining, loadErr)
			}
			if count := lib.database.File.Query().Where(file.ScanIDEQ(before.ScanID)).CountX(ctx); count != 205 {
				t.Fatalf("indexed files = %d, want 205", count)
			}
		})
	}
}

func TestScanResumesReconciliationWithoutWalkingAgain(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)
	client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		return pan.FilePage{}, errors.New("completed traversal must not restart")
	}
	queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)
	payload := domain.ScanPayload{ScanID: "finished-walk", Source: source,
		Scan: domain.ScanProgress{Stage: "reconciling", FilesScanned: 1, VideoFiles: 1, UnmatchedFiles: 1, DirectoriesScanned: 1}}
	lib.database.File.Create().SetFileID("indexed").SetName("unknown.mp4").SetSize(1).
		SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetScanID(payload.ScanID).ExecX(ctx)
	if err := scan.SaveScanProgress(ctx, lib.database.Task, queued.ID, payload); err != nil {
		t.Fatal(err)
	}
	queued = lib.database.Task.GetX(ctx, queued.ID)
	if err := lib.Scan(ctx, tasks.Job{ID: queued.ID, Payload: queued.Payload}); err != nil {
		t.Fatal(err)
	}
	after, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, queued.ID).Payload)
	if err != nil {
		t.Fatal(err)
	}
	payload.Scan.Stage = "done"
	if !reflect.DeepEqual(after, payload) || lib.database.File.Query().CountX(ctx) != 1 {
		t.Fatalf("reconciliation changed traversal results: %+v", after)
	}
}

func TestScanProgressKeepsRestartContextAndScanKind(t *testing.T) {
	for _, targeted := range []bool{false, true} {
		t.Run(map[bool]string{false: "full", true: "targeted"}[targeted], func(t *testing.T) {
			lib, queued, payload := libraryFixture(t)
			payload.Scan.FilesScanned = 100
			if targeted {
				payload.TargetID, payload.TargetPath, payload.TargetFile = "video", "/Movies/video.mp4", true
				payload.OfflineTaskID, payload.Code = 123, "ABP-001"
			}
			if err := scan.SaveScanProgress(t.Context(), lib.database.Task, queued.ID, payload); err != nil {
				t.Fatal(err)
			}
			record := lib.database.Task.GetX(t.Context(), queued.ID)
			restored, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
			if err != nil || !reflect.DeepEqual(restored, payload) {
				t.Fatalf("restart context changed: %+v err=%v", restored, err)
			}
			next, err := lib.EnqueueScan(t.Context(), payload.Source)
			if err != nil || (next.ID == queued.ID) == targeted {
				t.Fatalf("full-scan deduplication confused targeted=%t: %+v err=%v", targeted, next, err)
			}
		})
	}
}

func TestMixedScanPageRollsBackBothChangedFilesAndUnchangedMarkers(t *testing.T) {
	lib, queued, payload := libraryFixture(t)
	videos := []scan.Video{fixtureVideo("101", "ABP-001.mp4"), fixtureVideo("102", "ABP-002.mp4")}
	if err := indexScanPage(t.Context(), lib, queued.ID, "previous", "/Movies", videos, &payload); err != nil {
		t.Fatal(err)
	}
	lib.database.Task.DeleteOneID(queued.ID).ExecX(t.Context())
	videos[1] = fixtureVideo("102", "ABP-003.mp4")
	payload.ScanID = "failed"
	if err := scan.ProcessScanPage(t.Context(), lib.database, queued.ID, "/Movies", videos, &payload,
		func(videos []scan.Video) []scan.Video { return videos }, lib.tasks); err == nil {
		t.Fatal("scan page without a progress record unexpectedly committed")
	}
	for _, id := range []string{"101", "102"} {
		if got := lib.database.File.Query().Where(file.FileIDEQ(id)).OnlyX(t.Context()); got.ScanID != "previous" {
			t.Fatalf("file %s escaped rollback: %+v", id, got)
		}
	}
	if got := lib.database.File.Query().Where(file.FileIDEQ("102")).OnlyX(t.Context()); got.Name != "ABP-002.mp4" {
		t.Fatal("renamed file escaped rollback")
	}
	if lib.database.Movie.Query().CountX(t.Context()) != 2 {
		t.Fatal("new movie escaped rollback")
	}
}

func TestScanResolvesAndIndexesCurrentIdentityWithOneFileRead(t *testing.T) {
	lib, queued, payload := libraryFixture(t)
	ctx := t.Context()
	film := lib.database.Movie.Create().SetCode("OLD-001").SaveX(ctx)
	lib.database.File.Create().SetFileID("video").SetName("video.mp4").SetParentID("10").SetPath("/Movies/video.mp4").
		SetSize(1 << 30).SetSha1("original").SetAccountID(payload.Source.AccountID).SetRootID(payload.Source.Directory.ID).SetMovie(film).ExecX(ctx)
	// An already prepared filename/code must not override fresher catalogue data.
	videos := []scan.Video{{File: pan.File{ID: "video", ParentID: "10", Name: "video.mp4", Size: 1 << 30, SHA1: "original"}, Code: "STALE-001"}}
	film.Update().SetCode("CURRENT-001").ExecX(ctx)
	fileReads, movieReads := 0, 0
	lib.database.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			switch query.(type) {
			case *ent.FileQuery:
				fileReads++
			case *ent.MovieQuery:
				movieReads++
			}
			return next.Query(ctx, query)
		})
	}))
	payload.ScanID = "current"
	if err := scan.ProcessScanPage(ctx, lib.database, queued.ID, "/Movies", videos, &payload,
		func(videos []scan.Video) []scan.Video { return videos }, lib.tasks); err != nil {
		t.Fatal(err)
	}
	if fileReads != 1 || movieReads == 0 || videos[0].Code != "CURRENT-001" {
		t.Fatalf("scan reread or used stale identities: files=%d movies=%d videos=%#v", fileReads, movieReads, videos)
	}
	indexed := lib.database.File.Query().Where(file.FileIDEQ("video")).OnlyX(ctx)
	if indexed.MovieID == nil || *indexed.MovieID != film.ID || indexed.ScanID != "current" {
		t.Fatalf("scan changed a verified association: %#v", indexed)
	}
}

func TestScanCheckpointResumePreservesPreviousScannedFiles(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx := t.Context()
	source := firstMountedSource(t, lib.drive)

	rootDirID := source.Directory.ID
	entries := map[string][]pan.File{
		rootDirID: {
			{ID: "dir-1", ParentID: rootDirID, Name: "Dir1", IsDirectory: true},
			{ID: "dir-2", ParentID: rootDirID, Name: "Dir2", IsDirectory: true},
		},
		"dir-1": {
			{ID: "v1", ParentID: "dir-1", Name: "ABP-001.mp4", Size: 1 << 30, SHA1: "s1"},
		},
		"dir-2": {
			{ID: "v2", ParentID: "dir-2", Name: "ABP-002.mp4", Size: 1 << 30, SHA1: "s2"},
		},
	}
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if offset != 0 {
			return pan.FilePage{}, nil
		}
		files := entries[id]
		return pan.FilePage{Files: files, Total: len(files), Path: []pan.Directory{{ID: rootDirID}}}, nil
	}

	scanID := "test-scan-uuid-123"
	payload := domain.ScanPayload{
		ScanID: scanID,
		Source: source,
		Scan: domain.ScanProgress{
			Stage:                 "scanning",
			CurrentPath:           "/Movies/Dir1",
			DirectoriesDiscovered: 2,
			DirectoriesScanned:    1,
			FilesScanned:          1,
			VideoFiles:            1,
			MatchedFiles:          1,
			Movies:                1,
		},
	}
	v1 := scan.IdentifyVideo(pan.File{ID: "v1", ParentID: "dir-1", Name: "ABP-001.mp4", Size: 1 << 30, SHA1: "s1"})
	queued := lib.database.Task.Query().Where(task.TypeEQ("scan")).OnlyX(ctx)

	payload.ScanID = scanID

	if err := scan.ProcessScanPage(ctx, lib.database, queued.ID, "/Movies/Dir1", []scan.Video{v1}, &payload, nil, lib.tasks); err != nil {
		t.Fatal(err)
	}

	cp := []scan.Directory{{ID: "dir-2", Path: "/Movies/Dir2"}}
	if err := scan.SaveScanCheckpoint(ctx, lib.database, queued.ID, payload, cp); err != nil {
		t.Fatal(err)
	}

	taskRecord := lib.database.Task.GetX(ctx, queued.ID)
	if err := lib.Scan(ctx, tasks.Job{ID: taskRecord.ID, Payload: taskRecord.Payload}); err != nil {
		t.Fatal(err)
	}

	file1, err := lib.database.File.Query().Where(file.FileIDEQ("v1")).Only(ctx)
	if err != nil {
		t.Fatalf("file v1 from dir-1 was incorrectly deleted during resume reconciliation: %v", err)
	}
	if file1.ScanID != scanID {
		t.Fatalf("expected file1 scanID %s, got %s", scanID, file1.ScanID)
	}
	file2, err := lib.database.File.Query().Where(file.FileIDEQ("v2")).Only(ctx)
	if err != nil {
		t.Fatalf("file v2 from dir-2 was not indexed: %v", err)
	}
	if file2.ScanID != file1.ScanID {
		t.Fatalf("expected file2 scanID %s, got %s", scanID, file2.ScanID)
	}

	if !lib.database.Movie.Query().Where(movie.CodeEQ("ABP-001")).ExistX(ctx) {
		t.Fatal("ABP-001 movie was incorrectly deleted during resume reconciliation")
	}
	if !lib.database.Movie.Query().Where(movie.CodeEQ("ABP-002")).ExistX(ctx) {
		t.Fatal("ABP-002 movie was not indexed")
	}

	resumedTask := lib.database.Task.GetX(ctx, queued.ID)
	resumedPayload, err := tasks.DecodePayload[domain.ScanPayload](resumedTask.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if resumedPayload.Scan.Stage != "done" {
		t.Fatalf("expected stage 'done', got %q", resumedPayload.Scan.Stage)
	}
	remaining, err := scan.LoadScanCheckpoint(ctx, lib.database, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected empty checkpoint, got %+v", remaining)
	}
	if resumedPayload.Scan.Movies != 2 {
		t.Fatalf("expected 2 movies in scan progress, got %d", resumedPayload.Scan.Movies)
	}
}

func TestReconcileRollbackKeepsExport(t *testing.T) {
	lib, queued, payload := libraryFixture(t)
	ctx := t.Context()
	if err := indexScanPage(ctx, lib, queued.ID, "old", "/Movies", []scan.Video{fixtureVideo("101", "ABP-001.mp4")}, &payload); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := export.EmbyMovieDir(root, "ABP-001")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	exported := filepath.Join(dir, "ABP-001.strm")
	if err := os.WriteFile(exported, []byte("saved-media"), 0644); err != nil {
		t.Fatal(err)
	}
	// A missing task causes SaveScanProgress to fail after reconciliation work.
	payload.ScanID = "new"
	err := scan.ReconcileScan(ctx, lib.database, -1, &payload, lib.images, lib.tasks, export.Config{EmbyDir: root}, nil)
	if err == nil {
		t.Fatal("expected rollback")
	}
	if count := lib.database.Movie.Query().CountX(ctx); count != 1 {
		t.Fatalf("database did not roll back: %d", count)
	}
	if _, err := os.Stat(exported); err != nil {
		t.Fatalf("export deleted despite database rollback: %v", err)
	}
}
