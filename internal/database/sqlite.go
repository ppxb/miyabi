package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/panaccount"
	"github.com/ppxb/miyabi/internal/ent/panmount"
	_ "github.com/ppxb/miyabi/internal/ent/runtime" // Initialize schema hooks and defaults.
	_ "modernc.org/sqlite"
)

type Store struct {
	Client *ent.Client
	db     *sql.DB
}

// OfflineRecoveryFilter is shared with the query so SQLite can use the partial
// index. Older failures only resume if they have a persisted control action.
const OfflineRecoveryFilter = `status = 'running' OR (status = 'failed' AND (
	json_extract(recovery, '$.action') IN ('cancel','switch','submit') OR
	json_extract(recovery, '$.switch_pending') = 1))`

func Open(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}

	databasePath, err := filepath.Abs(filepath.Join(dataDir, "miyabi.db"))
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}

	db, err := sql.Open("sqlite", sqliteDSN(databasePath))
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	// WAL allows concurrent readers with one writer. Bound the pool so scans and
	// UI traffic cannot open an unbounded number of connections; recycle them
	// periodically while keeping a warm idle set.
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(time.Hour)
	db.SetConnMaxIdleTime(0)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite database: %w", err)
	}

	driver := entsql.OpenDB(dialect.SQLite, db)
	opts := []ent.Option{
		ent.Driver(driver),
		ent.Log(func(args ...any) {
			slog.Debug(fmt.Sprint(args...))
		}),
	}
	if slog.Default().Enabled(ctx, slog.LevelDebug) {
		opts = append(opts, ent.Debug())
	}
	client := ent.NewClient(opts...)
	if err := initializeSchema(ctx, db, client); err != nil {
		client.Close()
		return nil, err
	}
	if err := createIndexes(ctx, db); err != nil {
		client.Close()
		return nil, err
	}

	return &Store{Client: client, db: db}, nil
}

func (store *Store) Close() error {
	return store.Client.Close()
}

const (
	legacyMigrationVersion = 1
	mountMigrationVersion  = 2
)

func initializeSchema(ctx context.Context, db *sql.DB, client *ent.Client) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read database version: %w", err)
	}
	if version < legacyMigrationVersion {
		if err := runLegacyStep(ctx, db, prepareLegacyMigration); err != nil {
			return err
		}
	}
	if err := client.Schema.Create(ctx); err != nil {
		return fmt.Errorf("initialize database schema: %w", err)
	}
	if version < legacyMigrationVersion {
		if err := runLegacyStep(ctx, db, finishLegacyMigration); err != nil {
			return err
		}
	}
	if version < mountMigrationVersion {
		if err := migratePanMounts(ctx, db, client); err != nil {
			return err
		}
	}
	// The old path-only unique index blocks the same path queued for a second
	// media server; the composite (target, path) index replaces it.
	if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS emby_notifications_path_key`); err != nil {
		return fmt.Errorf("drop legacy notification path index: %w", err)
	}
	return nil
}

// migratePanMounts copies each account's legacy single mounted directory into
// pan_mounts, where every mounted directory lives as its own row. Reruns are
// safe: existing rows are kept and the version is recorded last.
func migratePanMounts(ctx context.Context, db *sql.DB, client *ent.Client) error {
	rows, err := client.PanAccount.Query().Where(panaccount.DirectoryIDNEQ("")).All(ctx)
	if err != nil {
		return fmt.Errorf("load legacy mounted directories: %w", err)
	}
	for _, row := range rows {
		exists, err := client.PanMount.Query().
			Where(panmount.AccountIDEQ(row.AccountID), panmount.DirectoryIDEQ(row.DirectoryID)).
			Exist(ctx)
		if err != nil {
			return fmt.Errorf("inspect legacy mount: %w", err)
		}
		if exists {
			continue
		}
		provider := row.Provider
		if provider == "" {
			provider = "115"
		}
		if _, err := client.PanMount.Create().
			SetAccountID(row.AccountID).
			SetProvider(provider).
			SetDirectoryID(row.DirectoryID).
			SetDirectoryName(row.DirectoryName).
			SetDirectoryPath(row.DirectoryPath).
			Save(ctx); err != nil {
			return fmt.Errorf("migrate mounted directory: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", mountMigrationVersion)); err != nil {
		return fmt.Errorf("record mount migration: %w", err)
	}
	return nil
}

func runLegacyStep(ctx context.Context, db *sql.DB, step func(context.Context, *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin legacy migration: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("recheck database version: %w", err)
	}
	if version >= legacyMigrationVersion {
		return nil
	}
	if err := step(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func prepareLegacyMigration(ctx context.Context, tx *sql.Tx) error {
	if err := dropConflictingActorAliases(ctx, tx); err != nil {
		return err
	}
	if err := recycleOrphanActorImages(ctx, tx); err != nil {
		return fmt.Errorf("move unowned actor images to recycle bin: %w", err)
	}
	return nil
}

func recycleOrphanActorImages(ctx context.Context, tx *sql.Tx) error {
	var nullable bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pragma_table_info('actor_images') WHERE name = 'actor_profile_images' AND "notnull" = 0
	)`).Scan(&nullable); err != nil || !nullable {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS actor_images_recycle AS SELECT * FROM actor_images WHERE 0;
		INSERT INTO actor_images_recycle SELECT * FROM actor_images WHERE actor_profile_images IS NULL;
		DELETE FROM actor_images WHERE actor_profile_images IS NULL;
	`)
	return err
}

// dropConflictingActorAliases removes rows that cannot satisfy the unique
// (actor, normalized) index and required foreign key in the current schema:
// orphaned aliases and repeated spellings of one name on one profile.
func dropConflictingActorAliases(ctx context.Context, tx *sql.Tx) error {
	var exists int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'actor_alias'`).Scan(&exists); err != nil {
		return fmt.Errorf("inspect actor_alias table: %w", err)
	}
	if exists == 0 {
		return nil
	}
	for _, statement := range []string{
		`DELETE FROM actor_alias WHERE actor_profile_aliases IS NULL`,
		`DELETE FROM actor_alias WHERE id NOT IN (SELECT min(id) FROM actor_alias GROUP BY actor_profile_aliases, normalized)`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("remove conflicting actor aliases: %w", err)
		}
	}
	return nil
}

func finishLegacyMigration(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS files_file_id_key`); err != nil {
		return fmt.Errorf("migrate file identity to account scope: %w", err)
	}
	for _, table := range []string{"actors", "actor_profiles", "tags"} {
		var count int
		query := fmt.Sprintf("SELECT count(*) FROM pragma_table_info('%s') WHERE name = 'name_zht'", table)
		if err := tx.QueryRowContext(ctx, query).Scan(&count); err != nil {
			return fmt.Errorf("inspect %s.name_zht: %w", table, err)
		}
		if count == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s DROP COLUMN name_zht", table)); err != nil {
			return fmt.Errorf("drop %s.name_zht: %w", table, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", legacyMigrationVersion)); err != nil {
		return fmt.Errorf("record legacy migration: %w", err)
	}
	return nil
}

func sqliteDSN(databasePath string) string {
	path := filepath.ToSlash(databasePath)
	if volume := filepath.VolumeName(databasePath); volume != "" {
		path = "/" + path
	}

	uri := url.URL{Scheme: "file", Path: path}
	query := uri.Query()
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	// WAL with NORMAL stays durable across application crashes; only a power
	// loss can roll back recent commits, without corrupting the database.
	query.Add("_pragma", "synchronous(NORMAL)")
	// Reserve the writer before a transaction reads. Scan transactions and
	// offline task updates must not race while upgrading a WAL read snapshot.
	query.Set("_txlock", "immediate")
	uri.RawQuery = query.Encode()
	return uri.String()
}
