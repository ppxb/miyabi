package database

import (
	"strings"
	"testing"
)

// The metadata cache pruner selects expired rows by expiry order. The index
// must exist on databases created before it was added and must be chosen for
// that query shape.
func TestMetadataCacheExpiryIndexSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database created before the index existed.
	if _, err := store.db.ExecContext(ctx, "DROP INDEX metadatacache_expires_at"); err != nil {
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
		"SELECT count(*) FROM pragma_index_list('metadata_caches') WHERE name = 'metadatacache_expires_at'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("metadatacache_expires_at missing after reopen")
	}

	plan := queryPlan(t, store, "SELECT id FROM metadata_caches WHERE expires_at < ? ORDER BY expires_at ASC LIMIT 500", "2026-12-09")
	if !strings.Contains(plan, "metadatacache_expires_at") {
		t.Fatalf("expiry index not used: %s", plan)
	}
}
