package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/nfo"
)

func assertUserVersion(t *testing.T, store *Store, want int) {
	t.Helper()
	var version int
	if err := store.db.QueryRowContext(t.Context(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

func TestOpenSkipsCompletedLegacyMigration(t *testing.T) {
	for _, version := range []int{mountMigrationVersion, mountMigrationVersion + 1} {
		t.Run(fmt.Sprintf("version_%d", version), func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			store, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			assertUserVersion(t, store, mountMigrationVersion)
			if _, err := store.db.ExecContext(ctx, fmt.Sprintf(`
				ALTER TABLE tags ADD COLUMN name_zht TEXT;
				PRAGMA user_version = %d`, version)); err != nil {
				_ = store.Close()
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			assertUserVersion(t, reopened, version)
			if !hasColumn(t, reopened, "tags", "name_zht") {
				t.Fatal("legacy cleanup ran again")
			}
		})
	}
}

func TestLegacyStepRechecksVersionAfterAnotherWriterCommits(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	writer, err := store.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for _, version := range []int{legacyMigrationVersion, legacyMigrationVersion + 1} {
		if _, err := writer.ExecContext(ctx, `PRAGMA user_version = 0`); err != nil {
			t.Fatal(err)
		}
		assertUserVersion(t, store, 0)
		if _, err := writer.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			t.Fatal(err)
		}
		if err := runLegacyStep(ctx, store.db, func(context.Context, *sql.Tx) error {
			return fmt.Errorf("migration ran after another writer committed version %d", version)
		}); err != nil {
			t.Fatal(err)
		}
		assertUserVersion(t, store, version)
	}
}

func TestLegacyMigrationRollsBackAndRetries(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.ExecContext(ctx, `
		PRAGMA user_version = 0;
		ALTER TABLE actors ADD COLUMN name_zht TEXT;
		ALTER TABLE tags ADD COLUMN name_zht TEXT;
		CREATE INDEX block_cleanup ON tags(name_zht)`); err != nil {
		t.Fatal(err)
	}
	if err := initializeSchema(ctx, store.db, store.Client); err == nil || !strings.Contains(err.Error(), "drop tags.name_zht") {
		t.Fatalf("expected blocked column migration, got %v", err)
	}
	assertUserVersion(t, store, 0)
	if !hasColumn(t, store, "actors", "name_zht") {
		t.Fatal("earlier column change was not rolled back")
	}
	if _, err := store.db.ExecContext(ctx, `DROP INDEX block_cleanup`); err != nil {
		t.Fatal(err)
	}
	if err := initializeSchema(ctx, store.db, store.Client); err != nil {
		t.Fatal(err)
	}
	assertUserVersion(t, store, mountMigrationVersion)
}

func TestOpenMigratesLegacyMountToPanMounts(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Client.PanAccount.Create().
		SetAccountID("A").
		SetProvider("guangya").
		SetAccessToken("token").
		SetDirectoryID("10").
		SetDirectoryName("Movies").
		SetDirectoryPath("/Movies").
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `PRAGMA user_version = 1`); err != nil {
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
	mounts, err := store.Client.PanMount.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 1 || mounts[0].AccountID != "A" || mounts[0].Provider != "guangya" ||
		mounts[0].DirectoryID != "10" || mounts[0].DirectoryName != "Movies" || mounts[0].DirectoryPath != "/Movies" {
		t.Fatalf("migrated mounts = %+v", mounts)
	}
	assertUserVersion(t, store, mountMigrationVersion)
}

func TestOpenDropsLegacyNameZhtColumns(t *testing.T) {
	directory := t.TempDir()
	store, err := Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	profile := store.Client.ActorProfile.Create().SetMatchKey("legacy").SetName("Legacy Actor").SaveX(t.Context())
	actor := store.Client.Actor.Create().SetProvider("fanza").SetSourceID("legacy-1").SetName("Legacy Actor").
		SetProfileID(profile.ID).SaveX(t.Context())
	for _, table := range []string{"actors", "actor_profiles", "tags"} {
		if _, err := store.db.ExecContext(t.Context(), "ALTER TABLE "+table+" ADD COLUMN name_zht TEXT"); err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(t.Context(), `PRAGMA user_version = 0`); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"actors", "actor_profiles", "tags"} {
		if hasColumn(t, store, table, "name_zht") {
			_ = store.Close()
			t.Fatalf("legacy %s.name_zht column was not dropped", table)
		}
	}
	if got := store.Client.ActorProfile.GetX(t.Context(), profile.ID); got.Name != "Legacy Actor" {
		_ = store.Close()
		t.Fatalf("profile data changed: %q", got.Name)
	}
	if got := store.Client.Actor.GetX(t.Context(), actor.ID); got.Name != "Legacy Actor" {
		_ = store.Close()
		t.Fatalf("actor data changed: %q", got.Name)
	}
	// The table rewrite must keep the profile edge's foreign key.
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("legacy-2").SetName("Another Actor").
		SetProfileID(profile.ID).SaveX(t.Context())
	var foreignKeys int
	if err := store.db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM pragma_foreign_key_list('actors') WHERE "table" = 'actor_profiles'`).
		Scan(&foreignKeys); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if foreignKeys == 0 {
		_ = store.Close()
		t.Fatal("actors -> actor_profiles foreign key was lost")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// The cleanup is idempotent and keeps a clean database clean.
	store, err = Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if hasColumn(t, store, "actors", "name_zht") {
		t.Fatal("second open reintroduced name_zht")
	}
}

func hasColumn(t *testing.T, store *Store, table, column string) bool {
	t.Helper()
	var count int
	query := fmt.Sprintf("SELECT count(*) FROM pragma_table_info('%s') WHERE name = ?", table)
	if err := store.db.QueryRowContext(t.Context(), query, column).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count > 0
}

func TestSQLiteBoundsConnectionPool(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if got := store.db.Stats().MaxOpenConnections; got != 8 {
		t.Fatalf("MaxOpenConnections = %d, want 8", got)
	}
}

func TestMovieActorReverseIndex(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	movie := store.Client.Movie.Create().SetCode("BE05-001").SaveX(ctx)
	profile := store.Client.ActorProfile.Create().SetMatchKey("be05").SetName("BE05 Actor").SaveX(ctx)
	actor := store.Client.Actor.Create().SetProvider("fanza").SetSourceID("be05-1").SetName("BE05 Actor").
		SetProfileID(profile.ID).SaveX(ctx)
	movie.Update().AddActorIDs(actor.ID).ExecX(ctx)

	rows, err := store.db.QueryContext(ctx, `EXPLAIN QUERY PLAN
		SELECT actors.actor_profile, COUNT(DISTINCT movie_actors.movie_id)
		FROM actors JOIN movie_actors ON movie_actors.actor_id = actors.id
		WHERE actors.actor_profile IN (?)
		GROUP BY actors.actor_profile`, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(details, "\n")
	if !strings.Contains(plan, "movie_actors_actor_id") || strings.Contains(plan, "SCAN movie_actors") {
		t.Fatalf("movie_actors reverse index not used: %s", plan)
	}
}

func TestSQLiteUsesWALSynchronousNormal(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var journalMode string
	var synchronous int
	if err := store.db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" || synchronous != 1 {
		t.Fatalf("journal_mode = %s, synchronous = %d; want wal and 1 (NORMAL)", journalMode, synchronous)
	}
}

func TestWatchHistoryCascadesWithMovieDeletion(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var foreignKeys int
	if err := store.db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM pragma_foreign_key_list('watch_histories') WHERE "table" = 'movies'`).
		Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys == 0 {
		t.Fatal("watch_histories.movie_id foreign key is missing")
	}
	movie := store.Client.Movie.Create().SetCode("BE30-001").SaveX(t.Context())
	store.Client.WatchHistory.Create().
		SetMovieID(movie.ID).SetFileID("video").SetPosition(12.5).SetDuration(100).
		SaveX(t.Context())
	if err := store.Client.Movie.DeleteOne(movie).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := store.Client.WatchHistory.Query().CountX(t.Context()); count != 0 {
		t.Fatalf("watch history rows survived the movie delete: %d", count)
	}
}

func TestScanCheckpointCascadesWithTaskDeletion(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	scanTask := store.Client.Task.Create().SetType("scan").SaveX(t.Context())
	store.Client.ScanCheckpoint.Create().SetTaskID(scanTask.ID).SetDirectories([]byte("checkpoint")).SaveX(t.Context())
	if err := store.Client.Task.DeleteOne(scanTask).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := store.Client.ScanCheckpoint.Query().CountX(t.Context()); count != 0 {
		t.Fatalf("scan checkpoints survived the task delete: %d", count)
	}
}

func TestClearRatingResetsNormalizedScore(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, withMetadata := range []bool{false, true} {
		movie := store.Client.Movie.Create().SetCode(fmt.Sprintf("SCORE-%v", withMetadata)).SetRating(4.5).SaveX(t.Context())
		if movie.Rating10 != 9 {
			t.Fatalf("initial rating = %v", movie.Rating10)
		}
		update := movie.Update().ClearRating()
		if withMetadata {
			update.SetMetadata(&nfo.Movie{Rating: 4.5, RatingMax: 5})
		}
		updated := update.SaveX(t.Context())
		if updated.Rating != nil || updated.Rating10 != 0 {
			t.Fatalf("cleared rating retains score %v", updated.Rating10)
		}
	}
}

func TestActorImageOwnershipSurvivesUpgrade(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	store, err := Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	profile := store.Client.ActorProfile.Create().SetMatchKey("owner").SetName("Owner").SaveX(ctx)
	_, err = store.db.ExecContext(ctx, `PRAGMA user_version = 0;
		ALTER TABLE actor_images RENAME TO empty_images;
		CREATE TABLE actor_images (
			id integer PRIMARY KEY AUTOINCREMENT, created_at datetime NOT NULL, updated_at datetime NOT NULL,
			provider text NOT NULL DEFAULT '', source_id text NOT NULL DEFAULT '', url text NOT NULL,
			role text NOT NULL DEFAULT '', position integer NOT NULL DEFAULT 0, actor_profile_images integer NULL,
			CONSTRAINT actor_images_actor_profiles_images FOREIGN KEY(actor_profile_images) REFERENCES actor_profiles(id) ON DELETE SET NULL
		);
		DROP TABLE empty_images;
		INSERT INTO actor_images(created_at,updated_at,url,actor_profile_images) VALUES
			(CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'portrait',?), (CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'orphan',NULL)`, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Client.ActorImage.Create().SetURL("unowned").Save(ctx); err == nil {
		t.Fatal("image without owner accepted")
	}
	if store.Client.ActorProfile.GetX(ctx, profile.ID).QueryImages().OnlyX(ctx).URL != "portrait" {
		t.Fatal("image lost during upgrade")
	}
	var recycled string
	if err := store.db.QueryRowContext(ctx, `SELECT url FROM actor_images_recycle`).Scan(&recycled); err != nil || recycled != "orphan" {
		t.Fatalf("orphan image was not preserved: %v", err)
	}
	if err := store.Client.ActorProfile.DeleteOneID(profile.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if store.Client.ActorImage.Query().ExistX(ctx) {
		t.Fatal("images survived profile removal")
	}
}

func TestActorAliasesEnforceUniqueAndCascade(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	profile := store.Client.ActorProfile.Create().SetMatchKey("be31").SetName("BE31 Actor").SaveX(t.Context())
	normalized := domain.NormalizeActorName("Yua Mikami")
	store.Client.ActorAlias.Create().SetActorID(profile.ID).SetAlias("Yua Mikami").SetNormalized(normalized).SaveX(t.Context())
	if _, err := store.Client.ActorAlias.Create().
		SetActorID(profile.ID).SetAlias("yua mikami").SetNormalized(normalized).Save(t.Context()); err == nil {
		t.Fatal("duplicate (actor, normalized) alias was accepted")
	}
	other := store.Client.ActorProfile.Create().SetMatchKey("be31-2").SetName("Other Actor").SaveX(t.Context())
	store.Client.ActorAlias.Create().SetActorID(other.ID).SetAlias("Yua Mikami").SetNormalized(normalized).SaveX(t.Context())
	if err := store.Client.ActorProfile.DeleteOne(profile).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := store.Client.ActorAlias.Query().CountX(t.Context()); count != 1 {
		t.Fatalf("aliases after profile delete = %d, want 1 (other profile's)", count)
	}
}

func TestLibraryIndexesAndRecordsSurviveReopen(t *testing.T) {
	directory := t.TempDir()
	store, err := Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if store != nil {
			_ = store.Close()
		}
	})
	doc := &nfo.Movie{Code: "ABP-001", Title: "Preserved title", Zone: domain.ZoneUnknown,
		IDs:          []nfo.UniqueID{{Type: "javdb", Value: "movie-id"}},
		FieldSources: map[string]string{"title": "javdb"},
		Images:       []domain.ImageCandidate{{Provider: "javdb", Role: "preview", URL: "https://example.com/preview.jpg"}},
	}
	movie := store.Client.Movie.Create().SetCode(doc.Code).SetTitle(doc.Title).SetMetadata(doc).SaveX(t.Context())
	file := store.Client.File.Create().SetFileID("video").SetName("ABP-001.mp4").SetSize(1024).
		SetAccountID("100").SetRootID("10").SetMovie(movie).SaveX(t.Context())
	job := store.Client.Task.Create().SetType("scan").SetPayload(json.RawMessage(`{"fixture":"preserved"}`)).SaveX(t.Context())
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Client.Movie.GetX(t.Context(), movie.ID); got.Title != movie.Title || !reflect.DeepEqual(got.Metadata, doc) {
		t.Fatal("reopen changed movie metadata")
	}
	if got := store.Client.File.GetX(t.Context(), file.ID); got.MovieID == nil || *got.MovieID != movie.ID || got.FileID != file.FileID {
		t.Fatal("reopen changed a file association")
	}
	if got := store.Client.Task.GetX(t.Context(), job.ID); string(got.Payload) != `{"fixture":"preserved"}` {
		t.Fatal("reopen changed a stored task")
	}
	for _, check := range []struct{ query, index string }{
		{"SELECT id FROM files WHERE movie_files=1", "file_movie_files_account_id_root_id"},
		{"SELECT id FROM files WHERE movie_files=1 AND account_id='100' AND root_id='10'", "file_movie_files_account_id_root_id"},
		{"SELECT id FROM tasks WHERE type='scan' ORDER BY id DESC LIMIT 20", "task_type"},
	} {
		rows, err := store.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+check.query)
		if err != nil {
			t.Fatal(err)
		}
		var details []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		err = rows.Err()
		rows.Close()
		if err != nil || !strings.Contains(strings.Join(details, "\n"), "USING COVERING INDEX "+check.index) {
			t.Fatalf("index not used for %s: %v, %v", check.query, details, err)
		}
	}
}

func TestStoredTaskJSONSurvivesReopenWithoutReencoding(t *testing.T) {
	directory := t.TempDir()
	store, err := Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if store != nil {
			_ = store.Close()
		}
	})
	job := store.Client.Task.Create().SetType("scan").SaveX(t.Context())
	// Preserve numeric IDs and the stored checkpoint exactly across restarts.
	payload := `{"source":{"account_id":"100","directory":{"id":"10","path":"/Movies"}},"scan":{"stage":"scanning","files_scanned":7},"offline_task_id":9007199254740993,"scan_id":"current-scan","checkpoint":"[]"}`
	if _, err := store.db.ExecContext(t.Context(), "UPDATE tasks SET payload = ? WHERE id = ?", payload, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	loaded := store.Client.Task.GetX(t.Context(), job.ID)
	if string(loaded.Payload) != payload {
		t.Fatalf("stored task was changed or double encoded: %s", loaded.Payload)
	}
	var kind string
	var offlineID int64
	if err := store.db.QueryRowContext(t.Context(),
		"SELECT json_type(payload), json_extract(payload, '$.offline_task_id') FROM tasks WHERE id = ?", job.ID).
		Scan(&kind, &offlineID); err != nil {
		t.Fatal(err)
	}
	if kind != "object" || offlineID != 9007199254740993 {
		t.Fatalf("stored task no longer supports JSON identity queries: %s %d", kind, offlineID)
	}
}
