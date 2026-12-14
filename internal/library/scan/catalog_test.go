package scan

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestCatalogCodeRejectsCategoriesAndStripsReleaseMarkers(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"ABC-001", "ABC-001"},
		{"ABP-123-4K", "ABP-123"},
		{"ABP-123-CHS", "ABP-123"},
		{"Season 01", ""},
		{"Season01", ""},
		{"S01", ""},
		{"Series-01", ""},
		{"Vol-01", ""},
		{"Vol01", ""},
		{"Part-1", ""},
		{"CD01", ""},
		{"HD-1080", ""},
		{"ABP-123-CD1", "ABP-123"},
		{"ABP-123-UC", "ABP-123"},
		{"ABP-123-4K-CHS", "ABP-123"},
		{"Some Release", ""},
	} {
		if got := catalogCode(tc.name); got != tc.want {
			t.Errorf("catalogCode(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCatalogIndexFindsDirectAndNestedFiles(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	create := func(fileID, parentID, path, scanID, accountID, rootID string, isFolder bool) {
		t.Helper()
		if err := store.Client.File.Create().SetFileID(fileID).SetName(fileID + ".mp4").SetSize(1).
			SetParentID(parentID).SetPath(path).SetScanID(scanID).
			SetAccountID(accountID).SetRootID(rootID).SetIsFolder(isFolder).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	create("direct", "folder-direct", "/Movies/ABC-001/video.mkv", "previous", "account", "root", false)
	create("nested", "subdirectory", "/Movies/DEF-002/CD1/video.mkv", "previous", "account", "root", false)
	create("placeholder", "root", "/Movies/GHI-003", "previous", "account", "root", true)
	create("other-account", "folder-other", "/Movies/ZZZ-999/video.mkv", "previous", "other", "root", false)
	create("current-run", "folder-current", "/Movies/CUR-001/video.mkv", "current", "account", "root", false)

	run := &scanRun{scanner: &Scanner{db: store.Client}, payload: &domain.ScanPayload{
		ScanID: "current",
		Source: domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root"}},
	}}
	index, err := run.loadCatalogIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		folderID string
		path     string
		want     bool
	}{
		{"direct file", "folder-direct", "/Movies/ABC-001", true},
		{"nested file", "", "/Movies/DEF-002", true},
		{"placeholder is not a file", "", "/Movies/GHI-003", false},
		{"other account", "", "/Movies/ZZZ-999", false},
		{"current run already indexed", "", "/Movies/CUR-001", true},
		{"missing folder", "", "/Movies/MISSING-001", false},
	} {
		if got := index.hasFilesUnder(tc.folderID, tc.path); got != tc.want {
			t.Errorf("%s: hasFilesUnder(%q, %q) = %v, want %v", tc.name, tc.folderID, tc.path, got, tc.want)
		}
	}
}

type catalogSessionStub struct {
	drive.Session
	db       *ent.Client
	files    []pan.File
	children map[string][]pan.File
	listErr  error
	commits  int
}

func (s *catalogSessionStub) Commit(ctx context.Context, fn func(*ent.Tx) error) error {
	return ent.WithTx(ctx, s.db, fn)
}

func (s *catalogSessionStub) List(_ context.Context, id string, offset int) (pan.FilePage, error) {
	files := s.files
	if id != "root" {
		if id == "next" && s.listErr != nil {
			return pan.FilePage{}, s.listErr
		}
		files = s.children[id]
	}
	end := min(offset+100, len(files))
	return pan.FilePage{
		Files:   files[offset:end],
		Path:    []pan.Directory{{ID: "root", Name: "Movies"}},
		Total:   len(files),
		HasMore: new(end < len(files)),
	}, nil
}

func (s *catalogSessionStub) WithSource(_ context.Context, fn func() error) error {
	s.commits++
	return fn()
}

func TestCatalogMixedScanResumesWithDistinctMovies(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.Client
	job := db.Task.Create().SetType(tasks.KindScan.String()).SaveX(ctx)
	source := domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root", Path: "/Movies"}}
	payload := domain.ScanPayload{Source: source, ScanID: "current", FolderCatalog: true, Incremental: true}
	payload.Scan.DirectoriesDiscovered = 1
	retained := db.Movie.Create().SetCode("OLD-001").SaveX(ctx)
	db.File.Create().SetAccountID("account").SetRootID("root").SetFileID("old").SetParentID("indexed").
		SetName("OLD-001.mp4").SetSize(domain.MinVideoSize).SetMovieID(retained.ID).SetScanID("previous").ExecX(ctx)
	sess := &catalogSessionStub{db: db, files: []pan.File{
		{ID: "a", Name: "ABC-001", IsDirectory: true},
		{ID: "b", Name: "259LUXU-1899", IsDirectory: true},
		{ID: "alias", Name: "LUXU-1899.mp4", ParentID: "root", Size: domain.MinVideoSize},
		{ID: "extra", Name: "XYZ-002.mp4", ParentID: "root", Size: domain.MinVideoSize},
		{ID: "small", Name: "sample.mp4", ParentID: "root", Size: 1},
		{ID: "sidecar", Name: "XYZ-002.nfo", ParentID: "root"},
	}}
	// The next listing fails just after the first periodic checkpoint.
	sess.files = append(sess.files, pan.File{ID: "indexed", Name: "Collection", IsDirectory: true})
	for i := 2; i < checkpointEvery; i++ {
		sess.files = append(sess.files, pan.File{ID: fmt.Sprint(i), Name: fmt.Sprintf("Collection %d", i), IsDirectory: true})
	}
	sess.files = append(sess.files, pan.File{ID: "next", Name: "Other", IsDirectory: true})
	scanner := &Scanner{db: db, exportMgr: export.NewManager(export.Config{})}
	start := Directory{ID: "root", Path: "/Movies"}
	sess.listErr = errors.New("interrupted listing")
	run := scanRun{scanner: scanner, session: sess, payload: &payload, taskID: job.ID}
	if err := run.walk(ctx, start, false); !errors.Is(err, sess.listErr) {
		t.Fatalf("first walk = %v", err)
	}
	if payload.Scan.Movies != 4 || payload.Scan.VideoFiles != 3 || payload.Scan.MatchedFiles != 2 || payload.Scan.UnmatchedFiles != 1 {
		t.Fatalf("mixed listing = %+v", payload.Scan)
	}
	resumed, err := tasks.DecodePayload[domain.ScanPayload](db.Task.GetX(ctx, job.ID).Payload)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Scan.Movies != 4 || resumed.Scan.DirectoriesScanned != checkpointEvery-1 {
		t.Fatalf("checkpoint = %+v", resumed.Scan)
	}
	sess.listErr = nil
	sess.children = map[string][]pan.File{"next": {{ID: "last", Name: "DEF-003.mp4", ParentID: "next", Size: domain.MinVideoSize}}}
	retry := scanRun{scanner: scanner, session: sess, payload: &resumed, taskID: job.ID}
	if err := retry.walk(ctx, start, true); err != nil {
		t.Fatal(err)
	}
	result, err := tasks.DecodePayload[domain.ScanPayload](db.Task.GetX(ctx, job.ID).Payload)
	if err != nil {
		t.Fatal(err)
	}
	p := result.Scan
	if p.Stage != "done" || p.Movies != 5 || p.VideoFiles != 4 || p.FilesScanned != 5 || p.MatchedFiles != 3 || p.UnmatchedFiles != 1 || p.DirectoriesSkipped != 3 {
		t.Fatalf("resumed scan = %+v", p)
	}
}

func TestTargetWalkExpandsCatalogFoldersAndDeduplicatesPages(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.Client
	job := db.Task.Create().SetType(tasks.KindScan.String()).SaveX(ctx)
	video := pan.File{ID: "video", Name: "ABC-001.mp4", ParentID: "film", Size: domain.MinVideoSize}
	files := []pan.File{video}
	for i := 1; i < 100; i++ {
		files = append(files, pan.File{ID: fmt.Sprint(i), Name: "extra.txt"})
	}
	sess := &catalogSessionStub{db: db, children: map[string][]pan.File{
		"target": {{ID: "film", Name: "ABC-001", IsDirectory: true}, {ID: "other", Name: "Other", IsDirectory: true}},
		"film":   append(files, video, pan.File{ID: "target", Name: "Target", IsDirectory: true}),
		"other":  {{ID: video.ID, Name: video.Name, ParentID: "other", Size: video.Size}},
	}}
	payload := domain.ScanPayload{
		Source: domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root", Path: "/Movies"}},
		ScanID: "current", TargetID: "target", TargetPath: "/Movies/Target", FolderCatalog: true,
	}
	run := scanRun{scanner: &Scanner{db: db, exportMgr: export.NewManager(export.Config{})}, session: sess, payload: &payload, taskID: job.ID}
	if err := run.walk(ctx, Directory{ID: payload.TargetID, Path: payload.TargetPath}, false); err != nil {
		t.Fatal(err)
	}
	if p := payload.Scan; p.DirectoriesScanned != 3 || p.FilesScanned != 100 || p.VideoFiles != 1 || p.Movies != 1 {
		t.Fatalf("target scan = %+v", p)
	}
	if record := db.File.Query().OnlyX(ctx); record.IsFolder || record.FileID != video.ID {
		t.Fatal("target scan must index the video inside a numbered folder")
	}
}

func TestCatalogRollbackDoesNotCountMovies(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.Client
	job := db.Task.Create().SetType(tasks.KindScan.String()).SaveX(ctx)
	run := scanRun{scanner: &Scanner{db: db}, taskID: job.ID, movieIDs: make(map[int]struct{}), payload: &domain.ScanPayload{
		ScanID: "current", Source: domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root"}},
	}}
	rollback := errors.New("rollback")
	err = ent.WithTx(ctx, db, func(tx *ent.Tx) error {
		videos := []Video{{File: pan.File{ID: "v", Name: "ABC-001.mp4", Size: domain.MinVideoSize}, Code: "ABC-001"}}
		if err := run.processPageTx(ctx, tx, "/Movies", videos, nil); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) || len(run.movieIDs) != 0 || run.payload.Scan.Movies != 0 {
		t.Fatalf("rollback = %v, movie IDs = %v, progress = %+v", err, run.movieIDs, run.payload.Scan)
	}
}

func TestCatalogDirectoryBatchesFolderCommitsAndNotifications(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Existing and newly created movies both count towards the scan.
	if err := store.Client.Movie.Create().SetCode("ABC-001").SetTitle("ABC-001").Exec(ctx); err != nil {
		t.Fatal(err)
	}

	const totalFolders = 125
	files := make([]pan.File, 0, totalFolders)
	for i := 1; i <= totalFolders-1; i++ {
		files = append(files, pan.File{
			ID:          fmt.Sprintf("dir-%03d", i),
			Name:        fmt.Sprintf("ABC-%03d", i),
			IsDirectory: true,
		})
	}
	// Add a duplicate code with a different folder ID in the second batch.
	files = append(files, pan.File{
		ID:          "dir-dup",
		Name:        "ABC-124-4K",
		IsDirectory: true,
	})

	sess := &catalogSessionStub{files: files}
	tasksSvc := tasks.NewService(store.Client, tasks.NewRegistry())
	beforeRev := tasksSvc.Revisions().Library
	run := &scanRun{
		scanner:         &Scanner{db: store.Client, tasksSvc: tasksSvc},
		session:         sess,
		seenDirectories: map[string]bool{"root": true},
		movieIDs:        make(map[int]struct{}),
		payload: &domain.ScanPayload{
			ScanID: "scan-1",
			Source: domain.LibrarySource{
				AccountID: "acc-1",
				Directory: domain.LibraryDirectory{ID: "root", Path: "/Movies"},
			},
		},
	}

	indexed, err := run.loadCatalogIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run.catalog = indexed
	if err := run.indexDirectory(ctx, Directory{ID: "root", Path: "/Movies"}); err != nil {
		t.Fatal(err)
	}

	// 125 folders -> 2 batches (100 + 25), not 125 separate transactions/notifications.
	if sess.commits != 2 {
		t.Fatalf("commits = %d, want 2", sess.commits)
	}
	if gotRev := tasksSvc.Revisions().Library - beforeRev; gotRev != 2 {
		t.Fatalf("library notifications = %d, want 2", gotRev)
	}
	if run.payload.Scan.Movies != 124 {
		t.Fatalf("Scan.Movies = %d, want 124", run.payload.Scan.Movies)
	}
	placeholders, err := store.Client.File.Query().Where(file.IsFolderEQ(true)).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if placeholders != totalFolders {
		t.Fatalf("placeholders = %d, want %d", placeholders, totalFolders)
	}
}
