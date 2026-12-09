package scan

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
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
