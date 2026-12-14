package scan

import (
	"context"
	"fmt"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent/file"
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
	files   []pan.File
	commits int
}

func (s *catalogSessionStub) List(_ context.Context, _ string, offset int) (pan.FilePage, error) {
	if offset >= len(s.files) {
		return pan.FilePage{Path: []pan.Directory{{ID: "root", Name: "Movies"}}, Total: len(s.files)}, nil
	}
	end := min(offset+100, len(s.files))
	return pan.FilePage{
		Files:   s.files[offset:end],
		Path:    []pan.Directory{{ID: "root", Name: "Movies"}},
		Total:   len(s.files),
		HasMore: new(end < len(s.files)),
	}, nil
}

func (s *catalogSessionStub) WithSource(_ context.Context, fn func() error) error {
	s.commits++
	return fn()
}

func TestCatalogDirectoryBatchesFolderCommitsAndNotifications(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Seed one pre-existing movie so newly-created movie counting is verified.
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
		scanner: &Scanner{db: store.Client, tasksSvc: tasksSvc},
		session: sess,
		seen:    map[string]bool{"root": true},
		codes:   make(map[string]bool),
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
	if err := run.catalogDirectory(ctx, Directory{ID: "root", Path: "/Movies"}, nil, indexed); err != nil {
		t.Fatal(err)
	}

	// 125 folders -> 2 batches (100 + 25), not 125 separate transactions/notifications.
	if sess.commits != 2 {
		t.Fatalf("commits = %d, want 2", sess.commits)
	}
	if gotRev := tasksSvc.Revisions().Library - beforeRev; gotRev != 2 {
		t.Fatalf("library notifications = %d, want 2", gotRev)
	}
	// 124 unique codes total, 1 pre-existing -> 123 newly created movies.
	if run.payload.Scan.Movies != 123 {
		t.Fatalf("Scan.Movies = %d, want 123", run.payload.Scan.Movies)
	}
	placeholders, err := store.Client.File.Query().Where(file.IsFolderEQ(true)).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if placeholders != totalFolders {
		t.Fatalf("placeholders = %d, want %d", placeholders, totalFolders)
	}
}
