package database

import (
	"strings"
	"testing"
)

// Actor filters match names directly. The index must exist on databases
// created before it was added and must be chosen for that query shape.
func TestActorNameIndexSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database created before the index existed.
	if _, err := store.db.ExecContext(ctx, "DROP INDEX actor_name"); err != nil {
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
		"SELECT count(*) FROM pragma_index_list('actors') WHERE name = 'actor_name'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("actor_name missing after reopen")
	}

	plan := queryPlan(t, store, "SELECT id FROM actors WHERE name IN (?, ?)", "Actor One", "Actor Two")
	if !strings.Contains(plan, "actor_name") {
		t.Fatalf("name index not used: %s", plan)
	}
}
