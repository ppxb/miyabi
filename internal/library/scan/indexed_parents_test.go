package scan

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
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
	if len(parents) != 2 || !parents["dir-a"] || !parents["dir-b"] {
		t.Fatalf("parents = %v, want only dir-a and dir-b", parents)
	}
}
