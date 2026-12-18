package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/ent/embynotification"
)

func TestOpenMigratesLegacyNotificationTarget(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "miyabi.db")
	raw, err := sql.Open("sqlite", filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		CREATE TABLE emby_notifications (
			id integer NOT NULL PRIMARY KEY AUTOINCREMENT,
			created_at datetime NOT NULL,
			updated_at datetime NOT NULL,
			path text NOT NULL,
			revision integer NOT NULL DEFAULT (1),
			attempts integer NOT NULL DEFAULT (0),
			next_attempt_at datetime NOT NULL,
			last_error text NOT NULL DEFAULT ('')
		);
		CREATE UNIQUE INDEX emby_notifications_path_key ON emby_notifications (path);
		INSERT INTO emby_notifications (created_at, updated_at, path, next_attempt_at)
		VALUES ('2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '/legacy/path', '2026-01-01T00:00:00Z');
		PRAGMA user_version = 1;`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	row := store.Client.EmbyNotification.Query().OnlyX(ctx)
	if row.Target != "emby" || row.Path != "/legacy/path" {
		t.Fatalf("legacy row = %+v", row)
	}
	var oldIndexes int
	if err := store.db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'emby_notifications_path_key'`).Scan(&oldIndexes); err != nil {
		t.Fatal(err)
	}
	if oldIndexes != 0 {
		t.Fatal("legacy path-only unique index was not dropped")
	}
	store.Client.EmbyNotification.Create().SetTarget("jellyfin").SetPath("/legacy/path").SetNextAttemptAt(row.NextAttemptAt).SaveX(ctx)
	if _, err := store.Client.EmbyNotification.Create().SetTarget("emby").SetPath("/legacy/path").SetNextAttemptAt(row.NextAttemptAt).Save(ctx); err == nil {
		t.Fatal("duplicate (target, path) row was accepted")
	}
	if count := store.Client.EmbyNotification.Query().Where(embynotification.TargetEQ("jellyfin")).CountX(ctx); count != 1 {
		t.Fatalf("jellyfin rows = %d", count)
	}
}
