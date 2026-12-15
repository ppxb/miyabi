package database

import (
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/ent"
)

func TestFileIdentityUpgradePreservesRowsAndScopesUniqueness(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	film := store.Client.Movie.Create().SetCode("ABC-001").SaveX(ctx)
	first := store.Client.File.Create().SetAccountID("a").SetRootID("root").SetFileID("same").
		SetName("first.mp4").SetSize(1).SetMovieID(film.ID).SaveX(ctx)
	// Reproduce the indexes created by the previous Ent File schema.
	if _, err := store.db.ExecContext(ctx, `CREATE UNIQUE INDEX files_file_id_key ON files(file_id);
		DROP INDEX file_account_id_file_id; DROP INDEX file_file_id;
		PRAGMA user_version = 0`); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Client.File.Create().SetAccountID("b").SetFileID("same").SetName("other.mp4").SetSize(2).Save(ctx); err != nil {
		_ = store.Close()
		t.Fatalf("same ID on a second account: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.Client.File.Query().CountX(ctx) != 2 {
		t.Fatal("reopening lost a file")
	}
	if err := store.Client.File.Create().SetAccountID("a").SetFileID("same").SetName("duplicate.mp4").SetSize(3).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("duplicate ID on original account: %v", err)
	}
	if got := store.Client.File.GetX(ctx, first.ID); got.AccountID != "a" || got.RootID != "root" || got.MovieID == nil || *got.MovieID != film.ID {
		t.Fatal("original file association lost")
	}
}

// Catalog scans group indexed files by parent inside one account and root. The
// index must appear on databases created before it existed and be chosen for
// that query shape.
func TestFileParentIndexSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database created before the index existed.
	if _, err := store.db.ExecContext(ctx, "DROP INDEX file_account_id_root_id_parent_id_is_folder"); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var count int
	if err := store.db.QueryRowContext(ctx,
		"SELECT count(*) FROM pragma_index_list('files') WHERE name = 'file_account_id_root_id_parent_id_is_folder'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("file parent index missing after reopen")
	}

	plan := queryPlan(t, store,
		"SELECT id FROM files WHERE account_id = ? AND root_id = ? AND parent_id = ? AND is_folder = 0",
		"account", "root", "parent")
	// Require a search; a whole-index scan also mentions the index name.
	if !strings.Contains(plan, "USING INDEX file_account_id_root_id_parent_id_is_folder (") &&
		!strings.Contains(plan, "USING COVERING INDEX file_account_id_root_id_parent_id_is_folder (") {
		t.Fatalf("file parent index not searched: %s", plan)
	}

	// The catalog snapshot groups by parent after filtering one account/root;
	// the index must also provide that order without a temporary B-tree.
	groupPlan := queryPlan(t, store,
		"SELECT parent_id FROM files WHERE account_id = ? AND root_id = ? AND is_folder = 0 GROUP BY parent_id",
		"account", "root")
	if !strings.Contains(groupPlan, "file_account_id_root_id_parent_id_is_folder") {
		t.Fatalf("file parent index not used for catalog grouping: %s", groupPlan)
	}
	if strings.Contains(groupPlan, "TEMP B-TREE") {
		t.Fatalf("catalog grouping still needs a temporary B-tree: %s", groupPlan)
	}
}
