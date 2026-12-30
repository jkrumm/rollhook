package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Open opens (or creates) the SQLite database at dataDir/rollhook.db.
// It enables WAL mode and runs idempotent migrations.
func Open(dataDir string) (*sql.DB, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755); err != nil {
		return nil, fmt.Errorf("create logs dir: %w", err)
	}

	ctx := context.Background()
	dbPath := filepath.Join(dataDir, "rollhook.db")
	database, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// One connection serializes every query of the process, reads included. PRAGMA busy_timeout is
	// per-connection and not inherited by a new pool connection, so a second one would fail with
	// SQLITE_BUSY. A query therefore waits for open rows: close them before the next one.
	database.SetMaxOpenConns(1)

	// WAL lets another process (the sqlite3 shell) read while the server writes.
	if _, err := database.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		return nil, fmt.Errorf("enable WAL: %w", err)
	}
	if _, err := database.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		return nil, fmt.Errorf("set busy_timeout: %w", err)
	}

	if err := migrate(database); err != nil {
		database.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	if err := database.PingContext(ctx); err != nil {
		database.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return database, nil
}

// schemaVersion is the PRAGMA user_version of the current schema. Version 2 added jobs.rollout,
// version 3 jobs.project,
// version 4 the commit columns, version 5 jobs.steps.
const schemaVersion = 5

// migrate brings the database to schemaVersion. A database without a version is either new
// (CREATE TABLE builds the whole table) or one from before versions existed; that one and one of an
// older version may lack columns the table later gained: addMissingColumns adds them.
func migrate(db *sql.DB) error {
	ctx := context.Background()
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if version >= schemaVersion {
		return nil
	}

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS jobs (
			id           TEXT PRIMARY KEY,
			app          TEXT NOT NULL,
			status       TEXT NOT NULL DEFAULT 'queued',
			image_tag    TEXT NOT NULL,
			trigger      TEXT NOT NULL DEFAULT 'deploy',
			compose_path TEXT,
			service      TEXT,
			project      TEXT,
			error        TEXT,
			failure      TEXT,
			trace_id     TEXT,
			rollout      TEXT,
			commit_sha     TEXT,
			commit_message TEXT,
			commit_author  TEXT,
			commit_url     TEXT,
			steps        TEXT,
			created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return fmt.Errorf("create jobs table: %w", err)
	}
	if err := addMissingColumns(ctx, db); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx,
		"CREATE INDEX IF NOT EXISTS jobs_service_history ON jobs (compose_path, service, created_at)"); err != nil {
		return fmt.Errorf("create jobs index: %w", err)
	}
	// PRAGMA takes no bind parameter; schemaVersion is a constant.
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("set user_version: %w", err)
	}
	return nil
}

// laterColumns are the columns an older jobs table may lack, with their definitions.
var laterColumns = []struct{ name, def string }{
	{"compose_path", "TEXT"},
	{"service", "TEXT"},
	{"trigger", "TEXT NOT NULL DEFAULT 'deploy'"},
	{"failure", "TEXT"},
	{"trace_id", "TEXT"},
	{"rollout", "TEXT"},
	{"project", "TEXT"},
	{"commit_sha", "TEXT"},
	{"commit_message", "TEXT"},
	{"commit_author", "TEXT"},
	{"commit_url", "TEXT"},
	{"steps", "TEXT"},
}

// addMissingColumns adds the columns of laterColumns that the jobs table lacks.
func addMissingColumns(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info(jobs)")
	if err != nil {
		return fmt.Errorf("PRAGMA table_info: %w", err)
	}
	defer rows.Close()

	have := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			colType string
			notNull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// The cursor holds the only connection until it is closed.
	if err := rows.Close(); err != nil {
		return err
	}

	for _, col := range laterColumns {
		if have[col.name] {
			continue
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN "+col.name+" "+col.def); err != nil {
			return fmt.Errorf("add %s column: %w", col.name, err)
		}
	}
	return nil
}
