package database

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/ent/movie"
)

func TestMovieFilterIndexesSurviveReopen(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	indexes := []string{"movie_scrape_status", "movie_maker_name", "movie_series_name"}
	// Simulate a database created before these indexes existed.
	for _, name := range indexes {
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

	for _, name := range indexes {
		var count int
		if err := store.db.QueryRowContext(ctx,
			"SELECT count(*) FROM pragma_index_list('movies') WHERE name = ?", name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("index %s missing after reopen", name)
		}
	}

	for i := range 5 {
		store.Client.Movie.Create().SetCode(fmt.Sprintf("ABP-%03d", i)).
			SetMakerName("Maker").SetSeriesName("Series").
			SetScrapeStatus(movie.ScrapeStatusDone).ExecX(ctx)
	}
	for _, check := range []struct{ query, index string }{
		{"SELECT id FROM movies WHERE scrape_status='done'", "movie_scrape_status"},
		{"SELECT id FROM movies WHERE maker_name IN ('Maker')", "movie_maker_name"},
		{"SELECT id FROM movies WHERE series_name IN ('Series')", "movie_series_name"},
	} {
		plan := queryPlan(t, store, check.query)
		if !strings.Contains(plan, "INDEX "+check.index) {
			t.Fatalf("index %s not used for %s: %s", check.index, check.query, plan)
		}
	}
}
