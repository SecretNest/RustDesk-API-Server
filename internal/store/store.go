// Package store persists users, tokens, devices, and address books in SQLite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	// ErrNotFound is returned when the requested row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned when a write collides with an existing row.
	ErrConflict = errors.New("conflict")
)

// Store is a handle to the database. It is safe for concurrent use.
type Store struct {
	db    *sql.DB
	clock func() time.Time // replaced in tests
}

// migrations are applied in order; never edit an entry once released, append a new one.
var migrations = []string{
	`CREATE TABLE users (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		name          TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT NOT NULL,
		display_name  TEXT NOT NULL DEFAULT '',
		email         TEXT NOT NULL DEFAULT '',
		note          TEXT NOT NULL DEFAULT '',
		is_admin      INTEGER NOT NULL DEFAULT 0,
		status        INTEGER NOT NULL DEFAULT 1,
		ab_guid       TEXT NOT NULL UNIQUE,
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE tokens (
		token_hash   TEXT PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		device_id    TEXT NOT NULL DEFAULT '',
		device_uuid  TEXT NOT NULL DEFAULT '',
		created_at   INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL
	);
	CREATE INDEX tokens_user ON tokens(user_id);
	CREATE TABLE devices (
		id             TEXT PRIMARY KEY,
		uuid           TEXT NOT NULL,
		user_id        INTEGER REFERENCES users(id) ON DELETE SET NULL,
		hostname       TEXT NOT NULL DEFAULT '',
		username       TEXT NOT NULL DEFAULT '',
		os             TEXT NOT NULL DEFAULT '',
		cpu            TEXT NOT NULL DEFAULT '',
		memory         TEXT NOT NULL DEFAULT '',
		version        TEXT NOT NULL DEFAULT '',
		info_json      TEXT NOT NULL DEFAULT '{}',
		last_online_at INTEGER NOT NULL,
		created_at     INTEGER NOT NULL
	);
	CREATE INDEX devices_user ON devices(user_id);
	CREATE TABLE ab_peers (
		user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		id        TEXT NOT NULL,
		data_json TEXT NOT NULL,
		PRIMARY KEY (user_id, id)
	) WITHOUT ROWID;
	CREATE TABLE ab_tags (
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name    TEXT NOT NULL,
		color   INTEGER NOT NULL,
		PRIMARY KEY (user_id, name)
	) WITHOUT ROWID;`,

	// A login that could not claim a device because another account owns its ID.
	`ALTER TABLE devices ADD COLUMN refused_user TEXT NOT NULL DEFAULT '';
	ALTER TABLE devices ADD COLUMN refused_at INTEGER NOT NULL DEFAULT 0;`,
}

// Open opens (creating if needed) the database file at path and applies pending migrations.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection serializes all access, which keeps SQLite free of lock contention.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, clock: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return s, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var applied int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&applied); err != nil {
		return err
	}
	for i := applied; i < len(migrations); i++ {
		err := s.tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_version (version) VALUES (?)`, i+1)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}

// tx runs fn in a transaction, committing when fn returns nil.
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) now() int64 { return s.clock().Unix() }

// isConstraint reports whether err is a UNIQUE or PRIMARY KEY violation.
func isConstraint(err error) bool {
	return err != nil && strings.Contains(err.Error(), "constraint failed")
}

// affected maps "no row changed" to ErrNotFound.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
