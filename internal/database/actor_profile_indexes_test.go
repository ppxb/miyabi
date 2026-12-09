package database

import (
	"strings"
	"testing"
)

// Actor image and alias lookups filter by profile, so both tables index their
// profile column. The indexes must appear on databases created before they
// existed and must be chosen for those query shapes.
func TestActorProfileIndexesSurviveReopen(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database created before the indexes existed.
	for _, name := range []string{"actorimage_actor_profile_images", "actoralias_actor_profile_aliases"} {
		if _, err := store.db.ExecContext(ctx, "DROP INDEX "+name); err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cases := []struct {
		table string
		index string
		query string
	}{
		{"actor_images", "actorimage_actor_profile_images", "SELECT id FROM actor_images WHERE actor_profile_images = ?"},
		{"actor_alias", "actoralias_actor_profile_aliases", "SELECT id FROM actor_alias WHERE actor_profile_aliases = ?"},
	}
	for _, tc := range cases {
		var count int
		if err := store.db.QueryRowContext(ctx,
			"SELECT count(*) FROM pragma_index_list('"+tc.table+"') WHERE name = ?", tc.index).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s missing after reopen", tc.index)
		}
		plan := queryPlan(t, store, tc.query, 1)
		// Require a search; a whole-index scan also mentions the index name.
		if !strings.Contains(plan, "USING INDEX "+tc.index+" (") &&
			!strings.Contains(plan, "USING COVERING INDEX "+tc.index+" (") {
			t.Fatalf("%s not searched: %s", tc.index, plan)
		}
	}
}
