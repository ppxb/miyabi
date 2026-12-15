package database

import (
	"context"
	"database/sql"
	"fmt"
)

// createIndexes installs the indexes and triggers that Ent's schema cannot
// express: task reuse/workflow lookup, pending offline recovery, and the
// reverse movie-actor lookup.
func createIndexes(ctx context.Context, db *sql.DB) error {
	if err := createTaskIndexes(ctx, db); err != nil {
		return fmt.Errorf("initialize database indexes: %w", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS offline_pending_recovery
		ON offline_downloads(account_id, directory_id, id) WHERE `+OfflineRecoveryFilter); err != nil {
		return fmt.Errorf("index pending offline downloads: %w", err)
	}
	if err := createMovieActorIndex(ctx, db); err != nil {
		return fmt.Errorf("initialize join table indexes: %w", err)
	}
	return nil
}

// Ent only creates the (movie_id, actor_id) primary key for the join table.
// The actor catalog counts movies from the actor side, so it needs the reverse
// (actor_id, movie_id) index; the trailing movie_id keeps the count covering.
func createMovieActorIndex(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS movie_actors_actor_id
		ON movie_actors (actor_id, movie_id)`)
	return err
}

// Ent manages field indexes. The workflow indexes also depend on JSON fields.
func createTaskIndexes(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS task_scan_workflow
		ON tasks (json_extract(payload, '$.scan_task_id'), type, status, updated_at DESC, id DESC)`); err != nil {
		return err
	}

	// Only finished scans need reverse lookup. Running scans are already
	// visible, and their checkpoints may rewrite the payload many times.
	var installed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name='task_reuse_update'
	)`).Scan(&installed); err != nil {
		return err
	}
	if installed {
		return tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS task_reuse (
			scan_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
			child_id INTEGER NOT NULL,
			PRIMARY KEY (scan_id, child_id)
		) WITHOUT ROWID;
		CREATE INDEX IF NOT EXISTS task_reuse_child ON task_reuse(child_id);

		CREATE TRIGGER IF NOT EXISTS task_reuse_insert AFTER INSERT ON tasks
		WHEN NEW.type='scan' AND NEW.status IN ('done','failed')
		BEGIN
			INSERT OR IGNORE INTO task_reuse SELECT NEW.id, value
			FROM json_each(NEW.payload, '$.reused_tasks') WHERE type='integer';
		END;
		CREATE TRIGGER task_reuse_update AFTER UPDATE OF status, payload, type ON tasks
		WHEN (OLD.type='scan' AND OLD.status IN ('done','failed'))
		  OR (NEW.type='scan' AND NEW.status IN ('done','failed'))
		BEGIN
			DELETE FROM task_reuse WHERE scan_id=OLD.id;
			INSERT OR IGNORE INTO task_reuse SELECT NEW.id, value
			FROM json_each(NEW.payload, '$.reused_tasks')
			WHERE NEW.type='scan' AND NEW.status IN ('done','failed') AND type='integer';
		END;

		INSERT OR IGNORE INTO task_reuse
		SELECT t.id, ref.value FROM tasks t, json_each(t.payload, '$.reused_tasks') ref
		WHERE t.type='scan' AND t.status IN ('done','failed') AND ref.type='integer';`)
	if err != nil {
		return err
	}
	return tx.Commit()
}
