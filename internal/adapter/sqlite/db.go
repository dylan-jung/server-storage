// Package sqlite implements the repositories on SQLite.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/dylan-jung/cabinet/internal/domain"
)

// migrations are applied in order; the index of the last one applied is kept
// in PRAGMA user_version. Never edit an entry that has shipped: add a new one.
var migrations = []string{
	`CREATE TABLE users (
		id            TEXT PRIMARY KEY,
		username      TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash TEXT PRIMARY KEY,
		kind       TEXT NOT NULL,
		subject    TEXT NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE nodes (
		id           TEXT PRIMARY KEY,
		parent_id    TEXT REFERENCES nodes(id) ON DELETE CASCADE,
		name         TEXT NOT NULL,
		kind         TEXT NOT NULL CHECK (kind IN ('folder','file')),
		size         INTEGER NOT NULL DEFAULT 0,
		content_type TEXT NOT NULL DEFAULT '',
		blob_key     TEXT NOT NULL DEFAULT '',
		sha256       TEXT NOT NULL DEFAULT '',
		visibility   TEXT NOT NULL DEFAULT 'inherit',
		created_at   INTEGER NOT NULL,
		updated_at   INTEGER NOT NULL,
		trashed_at   INTEGER
	);
	CREATE UNIQUE INDEX nodes_live_name ON nodes(parent_id, name) WHERE trashed_at IS NULL;
	CREATE INDEX nodes_parent ON nodes(parent_id);
	CREATE TABLE shares (
		token         TEXT PRIMARY KEY,
		node_id       TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
		password_hash TEXT NOT NULL DEFAULT '',
		expires_at    INTEGER,
		created_at    INTEGER NOT NULL,
		downloads     INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO nodes (id, parent_id, name, kind, created_at, updated_at)
	VALUES ('root', NULL, '', 'folder', 0, 0);`,

	// Per-node public/private was replaced by share links as the only way
	// to let others in.
	`ALTER TABLE nodes DROP COLUMN visibility;`,
	`CREATE TABLE api_tokens (
		id           TEXT PRIMARY KEY,
		name         TEXT NOT NULL,
		token_hash   TEXT NOT NULL UNIQUE,
		read_only    INTEGER NOT NULL,
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER,
		last_used_at INTEGER
	);`,
	`ALTER TABLE nodes ADD COLUMN sealed_at INTEGER;`,
	`CREATE TABLE bundles (
		id         TEXT PRIMARY KEY,
		title      TEXT NOT NULL,
		path       TEXT NOT NULL,
		digest     TEXT NOT NULL,
		manifest   TEXT NOT NULL,
		files      INTEGER NOT NULL,
		bytes      INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		deleted_at INTEGER
	);
	CREATE UNIQUE INDEX bundles_digest ON bundles(digest) WHERE deleted_at IS NULL;
	CREATE TABLE bundle_files (
		bundle_id    TEXT NOT NULL REFERENCES bundles(id) ON DELETE CASCADE,
		path         TEXT NOT NULL,
		blob_key     TEXT NOT NULL,
		size         INTEGER NOT NULL,
		sha256       TEXT NOT NULL,
		content_type TEXT NOT NULL,
		PRIMARY KEY (bundle_id, path)
	);
	CREATE INDEX bundle_files_blob ON bundle_files(blob_key);`,
	`ALTER TABLE api_tokens ADD COLUMN publish INTEGER NOT NULL DEFAULT 0;`,
	`ALTER TABLE api_tokens ADD COLUMN issue INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE api_tokens ADD COLUMN issue_prefix TEXT NOT NULL DEFAULT '';
	CREATE TABLE upload_tickets (
		id          TEXT PRIMARY KEY,
		ticket_hash TEXT NOT NULL UNIQUE,
		folder      TEXT NOT NULL,
		path        TEXT NOT NULL,
		files       INTEGER NOT NULL DEFAULT 0,
		created_at  INTEGER NOT NULL,
		expires_at  INTEGER NOT NULL,
		finished_at INTEGER
	);`,
	`CREATE TABLE spaces (
		id         TEXT PRIMARY KEY,
		name       TEXT NOT NULL UNIQUE,
		root       TEXT NOT NULL UNIQUE,
		quota      INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	);
	ALTER TABLE bundles ADD COLUMN node TEXT NOT NULL DEFAULT '';
	CREATE INDEX bundles_node ON bundles(node);`,
	`ALTER TABLE api_tokens ADD COLUMN scope TEXT NOT NULL DEFAULT '';`,
	`CREATE TABLE connect_requests (
		id         TEXT PRIMARY KEY,
		service    TEXT NOT NULL,
		space      TEXT NOT NULL,
		access     TEXT NOT NULL,
		return_url TEXT NOT NULL,
		code       TEXT NOT NULL,
		claim_hash TEXT NOT NULL,
		origin     TEXT NOT NULL,
		state      TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		space_id   TEXT NOT NULL DEFAULT '',
		granted    TEXT NOT NULL DEFAULT '',
		token_ttl  INTEGER NOT NULL DEFAULT 0
	);`,
	`ALTER TABLE users ADD COLUMN subject TEXT NOT NULL DEFAULT '';`,
	// The tables take the model's words: a bundle is an artifact, a space
	// belongs to a connection.
	`ALTER TABLE bundles RENAME TO artifacts;
	ALTER TABLE bundle_files RENAME TO artifact_files;
	ALTER TABLE artifact_files RENAME COLUMN bundle_id TO artifact_id;
	ALTER TABLE spaces RENAME TO connections;
	DROP INDEX bundles_digest;
	DROP INDEX bundles_node;
	DROP INDEX bundle_files_blob;
	CREATE UNIQUE INDEX artifacts_digest ON artifacts(digest) WHERE deleted_at IS NULL;
	CREATE INDEX artifacts_node ON artifacts(node);
	CREATE INDEX artifact_files_blob ON artifact_files(blob_key);`,
	`ALTER TABLE artifacts ADD COLUMN context TEXT NOT NULL DEFAULT '[]';`,
	`ALTER TABLE artifacts ADD COLUMN stored_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE artifacts ADD COLUMN stored_by_name TEXT NOT NULL DEFAULT '';
	ALTER TABLE upload_tickets ADD COLUMN issued_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE upload_tickets ADD COLUMN issued_by_name TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE api_tokens ADD COLUMN keep_days INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE upload_tickets ADD COLUMN keep_days INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE artifacts ADD COLUMN kept_until INTEGER;
	CREATE INDEX artifacts_kept_until ON artifacts(kept_until) WHERE kept_until IS NOT NULL;`,
}

type DB struct {
	sql *sql.DB
}

// Open opens (creating if needed) the database at path and brings its schema
// up to date. Use ":memory:" for tests.
func Open(ctx context.Context, path string) (*DB, error) {
	return openAt(ctx, path, len(migrations))
}

// openAt stops migrating at the given schema version. Tests use it to build
// a database as an older release left it.
func openAt(ctx context.Context, path string, version int) (*DB, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	if path == ":memory:" {
		dsn = "file::memory:?_pragma=foreign_keys(1)"
	} else {
		dsn += "&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection keeps writes serialized (and an in-memory database alive).
	db.SetMaxOpenConns(1)
	d := &DB{sql: db}
	if err := d.migrate(ctx, version); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Close() error { return d.sql.Close() }

func (d *DB) migrate(ctx context.Context, target int) error {
	var version int
	if err := d.sql.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("database schema (v%d) is newer than this program (v%d)", version, len(migrations))
	}
	for i := version; i < target; i++ {
		tx, err := d.sql.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) ConnectRequests() *ConnectRequests { return &ConnectRequests{db: d.sql} }
func (d *DB) Nodes() *Nodes                     { return &Nodes{db: d.sql} }
func (d *DB) Users() *Users                     { return &Users{db: d.sql} }
func (d *DB) Sessions() *Sessions               { return &Sessions{db: d.sql} }
func (d *DB) Shares() *Shares                   { return &Shares{db: d.sql} }
func (d *DB) Tokens() *Tokens                   { return &Tokens{db: d.sql} }
func (d *DB) Artifacts() *Artifacts             { return &Artifacts{db: d.sql} }
func (d *DB) Tickets() *Tickets                 { return &Tickets{db: d.sql} }
func (d *DB) Connections() *Connections         { return &Connections{db: d.sql} }

// ---- shared helpers ----

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v) }

func msPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

func fromMsPtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.UnixMilli(v.Int64)
	return &t
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return domain.ErrNotFound
	case strings.Contains(err.Error(), "UNIQUE constraint failed"),
		strings.Contains(err.Error(), "PRIMARY KEY constraint failed"):
		return fmt.Errorf("%w: the name is already taken", domain.ErrConflict)
	}
	return err
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}
