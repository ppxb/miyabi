package scan

import (
	"fmt"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/file"
)

func TestIndexedParentSetSelectsDistinctScopedDirectories(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	create := func(fileID, parentID, scanID, accountID, rootID string) {
		t.Helper()
		if err := store.Client.File.Create().SetFileID(fileID).SetName(fileID + ".mp4").SetSize(1).
			SetParentID(parentID).SetAccountID(accountID).SetRootID(rootID).SetScanID(scanID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	create("a1", "dir-a", "previous", "account", "root")
	create("a2", "dir-a", "previous", "account", "root")
	create("b1", "dir-b", "previous", "account", "root")
	// Folder placeholders also make their parent an indexed directory.
	if err := store.Client.File.Create().SetFileID("p1").SetName("p1").SetSize(0).
		SetParentID("dir-placeholder").SetAccountID("account").SetRootID("root").SetScanID("previous").
		SetIsFolder(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// Files from the running scan are re-listed; other accounts, other roots
	// and empty parents are not indexed directories.
	create("c1", "dir-c", "current", "account", "root")
	create("o1", "dir-other-root", "previous", "account", "other-root")
	create("x1", "dir-other-account", "previous", "other-account", "root")
	create("e1", "", "previous", "account", "root")

	run := &scanRun{scanner: &Scanner{db: store.Client}, payload: &domain.ScanPayload{
		ScanID: "current",
		Source: domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root"}},
	}}
	parents, err := run.indexedParentSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) != 3 || !parents["dir-a"] || !parents["dir-b"] || !parents["dir-placeholder"] {
		t.Fatalf("parents = %v, want dir-a, dir-b and dir-placeholder", parents)
	}
}

func TestRetainSkippedDirectoriesCoversEveryBatch(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	create := func(fileID, parentID, path string) {
		t.Helper()
		if err := store.Client.File.Create().SetFileID(fileID).SetName(fileID + ".mp4").SetSize(1).
			SetParentID(parentID).SetPath(path).SetScanID("previous").
			SetAccountID("account").SetRootID("root").Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	directories := make([]Directory, 0, retainBatchSize+1)
	for i := 0; i <= retainBatchSize; i++ {
		dir := fmt.Sprintf("dir-%03d", i)
		directories = append(directories, Directory{ID: dir, Path: "/Movies/" + dir})
		create("direct-"+dir, dir, "/Movies/"+dir+"/video.mp4")
	}
	// The nested file has a different parent ID and is matched by path prefix.
	create("nested", "subdirectory", "/Movies/dir-000/subdirectory/video.mp4")
	if err := store.Client.File.Create().SetFileID("placeholder").SetName("placeholder").SetSize(0).
		SetParentID("dir-001").SetPath("/Movies/dir-001/ABC-001").SetScanID("previous").
		SetAccountID("account").SetRootID("root").SetIsFolder(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	create("keep", "unrelated", "/Movies/keep/video.mp4")
	directories = append(directories, Directory{ID: "literal", Path: "/Movies/Films_50%/"})
	create("literal", "nested", "/Movies/Films_50%/sub/video.mp4")
	create("case", "nested", "/Movies/films_50%/sub/video.mp4")
	create("wildcard", "nested", "/Movies/FilmsX500/sub/video.mp4")
	create("sibling", "nested", "/Movies/Films_50%Extra/video.mp4")
	create("parent-only", "literal", "")
	for _, scope := range []struct{ id, account, root string }{
		{"other-account", "other", "root"},
		{"other-root", "account", "other"},
	} {
		store.Client.File.Create().SetFileID(scope.id).SetName("other.mp4").SetSize(1).
			SetParentID("literal").SetPath("/Movies/Films_50%/other.mp4").SetScanID("previous").
			SetAccountID(scope.account).SetRootID(scope.root).ExecX(ctx)
	}

	run := &scanRun{scanner: &Scanner{db: store.Client}, payload: &domain.ScanPayload{
		ScanID: "current",
		Source: domain.LibrarySource{AccountID: "account", Directory: domain.LibraryDirectory{ID: "root"}},
	}, skippedDirectories: directories}
	if err := run.retainSkippedDirectories(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fileID string
		want   string
	}{
		{"direct-dir-000", "current"},
		{"direct-dir-050", "current"},
		{"direct-dir-" + fmt.Sprintf("%03d", retainBatchSize), "current"},
		{"nested", "current"},
		{"placeholder", "current"},
		{"keep", "previous"},
		{"literal", "current"},
		{"case", "previous"},
		{"wildcard", "previous"},
		{"sibling", "previous"},
		{"parent-only", "current"},
		{"other-account", "previous"},
		{"other-root", "previous"},
	} {
		record, err := store.Client.File.Query().Where(file.FileIDEQ(tc.fileID)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if record.ScanID != tc.want {
			t.Errorf("%s scan_id = %q, want %q", tc.fileID, record.ScanID, tc.want)
		}
	}
}
