# RustDesk API Server Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a standalone HTTP API server that gives the unmodified RustDesk 1.5.5 client account login, a personal address book, and a "my devices" list, shipped as a Docker image on GHCR and Alibaba Cloud ACR.

**Architecture:** One Go binary. `internal/store` owns SQLite and exposes typed read/write functions; `internal/auth` holds pure helpers (password hashing, tokens, login throttling); `internal/server` holds every HTTP handler and the embedded admin page; `cmd/rustdesk-api-server` wires configuration, startup, and shutdown.

**Tech Stack:** Go 1.27, `net/http` standard-library routing, `modernc.org/sqlite` v1.64.0 (pure Go), `golang.org/x/crypto` v0.60.0 (bcrypt), distroless runtime image, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-09-rustdesk-api-server-design.md`

## Global Constraints

- All documentation, comments, and user-facing strings are American English.
- Independent implementation: do not copy code from the RustDesk client (AGPL-3.0) or any other API server project. This repository is MIT.
- Module path: `github.com/SecretNest/RustDesk-API-Server`.
- External Go dependencies are exactly `modernc.org/sqlite` and `golang.org/x/crypto`. No others.
- No local Go toolchain: every Go command runs through `scripts/go` (Docker, `golang:1.27`).
- Any unmatched path under `/api/` returns `404` with JSON `{"error":"Not found"}`, never HTML or plain text.
- Every `/api/*` error body is JSON `{"error": "..."}`.
- "Action" endpoints return `200` with an **empty body** on success.
- Paginated endpoints read `current` (1-based) and `pageSize`, and return `{"total": N, "data": [...]}`. JSON arrays are never `null`.
- Passwords are 8 to 72 bytes. User names are 1 to 64 characters from `A-Z a-z 0-9 . _ @ -`, unique case-insensitively.
- Default listen address `:21114`; data directory `/data`; environment variable prefix `RDAPI_`.
- Image names: `ghcr.io/secretnest/rustdesk-api-server` and `${ACR_REGISTRY}/secretnest/rustdesk-api-server`.
- Work happens on branch `initial-implementation`; commits end with the `Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>` trailer.

## Review Focus

1. **Hostile device strings on the admin page.** `/api/sysinfo` is unauthenticated, so a hostname can be `<img src=x onerror=…>`. The admin page must render it as text. Pinned in Task 7 (CSP header test, and a test that `app.js` never uses `innerHTML`).
2. **Garbage pagination parameters.** `current=0`, `pageSize=abc`, `pageSize=100000000`, or no parameters at all must return a normal page, not a 500 or a negative offset. Pinned in Task 4 (`TestPage`).
3. **Malformed request bodies.** Non-JSON, a JSON array where an object is expected, `null`, a body over 1 MB, a peer with no `id`, `tags` that is not an array of strings: each must produce `400` JSON, never a panic or 500. Pinned in Tasks 4 and 5.
4. **Password length edges.** bcrypt rejects passwords over 72 bytes; creating a user or changing a password with a 73-byte or 7-byte password must return a clear `400`, not a 500. Pinned in Tasks 3 and 7.
5. **Login throttle flooding.** Failed logins for a million distinct user names must not grow memory without bound. Pinned in Task 3 (`TestThrottleIsBounded`).

---

## File Structure

```
scripts/go                              Docker wrapper for the Go toolchain
go.mod, go.sum
VERSION                                 release version, one line
.gitignore, .dockerignore
internal/store/store.go                 Open, migrations, tx helper, errors
internal/store/users.go                 users and tokens
internal/store/devices.go               devices
internal/store/ab.go                    address book peers and tags
internal/store/*_test.go
internal/auth/password.go               ValidatePassword, HashPassword, CheckPassword
internal/auth/token.go                  NewToken, HashToken
internal/auth/throttle.go               Throttle
internal/auth/*_test.go
internal/server/server.go               Server, routing, JSON helpers, auth middleware, pagination
internal/server/account.go              login-options, login, currentUser, logout
internal/server/ab.go                   address book endpoints
internal/server/devices.go              heartbeat, sysinfo, peers, users, device groups, ignored endpoints
internal/server/admin.go                admin API, self password change, static admin page
internal/server/bootstrap.go            initial admin creation
internal/server/web/{index.html,app.js,style.css}
internal/server/*_test.go
internal/config/config.go, config_test.go
cmd/rustdesk-api-server/main.go
Dockerfile
.github/workflows/ci.yml
.github/workflows/docker-publish.yml
README.md
```

---

### Task 1: Scaffold and store core (users, tokens)

**Files:**
- Create: `scripts/go`, `.gitignore`, `go.mod`, `internal/store/store.go`, `internal/store/users.go`
- Test: `internal/store/users_test.go`

**Interfaces:**
- Produces:
  - `store.Open(path string) (*Store, error)`, `(*Store).Close() error`
  - `store.ErrNotFound`, `store.ErrConflict`
  - `type User struct { ID int64; Name, PasswordHash, DisplayName, Email, Note string; IsAdmin bool; Status int; ABGuid string; CreatedAt int64 }`
  - `CreateUser(ctx, name, passwordHash string, isAdmin bool) (*User, error)`
  - `UserByName(ctx, name string) (*User, error)`, `UserByID(ctx, id int64) (*User, error)`
  - `ListUsers(ctx) ([]User, error)`, `CountUsers(ctx) (int, error)`
  - `SetUserPassword(ctx, id int64, hash string) error` (revokes the user's tokens)
  - `SetUserStatus(ctx, id int64, status int) error` (revokes tokens when status is 0)
  - `DeleteUser(ctx, id int64) error`
  - `InsertToken(ctx, tokenHash string, userID int64, deviceID, deviceUUID string) error`
  - `UserByTokenHash(ctx, tokenHash string) (*User, error)`
  - `DeleteToken(ctx, tokenHash string) error`
  - unexported `(*Store).tx(ctx, fn func(*sql.Tx) error) error`, `(*Store).now() int64`

- [ ] **Step 1: Create the branch and the toolchain wrapper**

```bash
git switch -c initial-implementation
mkdir -p scripts
```

`scripts/go`:

```sh
#!/bin/sh
# Runs the Go toolchain in Docker, so no local Go installation is needed.
# Usage: scripts/go test ./...
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
cache="${XDG_CACHE_HOME:-$HOME/.cache}/rustdesk-api-server-go"
mkdir -p "$cache"
exec docker run --rm \
  -u "$(id -u):$(id -g)" \
  -e HOME=/tmp -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e GOFLAGS=-buildvcs=false \
  -v "$cache:/cache" -v "$root:/src" -w /src \
  golang:1.27 go "$@"
```

```bash
chmod +x scripts/go
```

`.gitignore`:

```
/data/
*.db
*.db-shm
*.db-wal
/rustdesk-api-server
```

- [ ] **Step 2: Initialize the module**

```bash
scripts/go mod init github.com/SecretNest/RustDesk-API-Server
scripts/go get modernc.org/sqlite@v1.64.0 golang.org/x/crypto@v0.60.0
```

Expected: `go.mod` and `go.sum` exist; `go.mod` says `go 1.27` (any patch suffix is fine).

- [ ] **Step 3: Write the failing tests**

`internal/store/users_test.go`:

```go
package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

var ctx = context.Background()

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustUser(t *testing.T, s *Store, name string, admin bool) *User {
	t.Helper()
	u, err := s.CreateUser(ctx, name, "hash-"+name, admin)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "alice", "h", false); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s.Close()
	if _, err := s.UserByName(ctx, "alice"); err != nil {
		t.Fatalf("user lost after reopen: %v", err)
	}
}

func TestCreateUser(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", true)
	b := mustUser(t, s, "bob", false)
	if !a.IsAdmin || b.IsAdmin {
		t.Fatalf("admin flags wrong: %v %v", a.IsAdmin, b.IsAdmin)
	}
	if a.Status != 1 {
		t.Fatalf("new user status = %d, want 1", a.Status)
	}
	if len(a.ABGuid) != 36 || a.ABGuid == b.ABGuid {
		t.Fatalf("bad address book guids: %q %q", a.ABGuid, b.ABGuid)
	}
	if _, err := s.CreateUser(ctx, "ALICE", "h", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name in another case: err = %v, want ErrConflict", err)
	}
	n, err := s.CountUsers(ctx)
	if err != nil || n != 2 {
		t.Fatalf("CountUsers = %d, %v", n, err)
	}
}

func TestUserLookup(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "Alice", false)
	got, err := s.UserByName(ctx, "alice")
	if err != nil || got.ID != a.ID || got.Name != "Alice" {
		t.Fatalf("case-insensitive lookup failed: %+v, %v", got, err)
	}
	if _, err := s.UserByName(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := s.UserByID(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	list, err := s.ListUsers(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListUsers = %v, %v", list, err)
	}
}

func TestTokenLifecycle(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	if err := s.InsertToken(ctx, "th1", a.ID, "123", "uuid"); err != nil {
		t.Fatal(err)
	}
	got, err := s.UserByTokenHash(ctx, "th1")
	if err != nil || got.ID != a.ID {
		t.Fatalf("UserByTokenHash = %+v, %v", got, err)
	}
	if err := s.DeleteToken(ctx, "th1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByTokenHash(ctx, "th1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: err = %v, want ErrNotFound", err)
	}
}

func TestTokensRevoked(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)

	check := func(label string, revoke func() error) {
		t.Helper()
		if err := s.InsertToken(ctx, label, a.ID, "", ""); err != nil {
			t.Fatal(err)
		}
		if err := revoke(); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if _, err := s.UserByTokenHash(ctx, label); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: token survived, err = %v", label, err)
		}
	}
	check("password", func() error { return s.SetUserPassword(ctx, a.ID, "new") })
	check("disable", func() error { return s.SetUserStatus(ctx, a.ID, 0) })
	check("delete", func() error { return s.DeleteUser(ctx, a.ID) })

	if err := s.SetUserPassword(ctx, a.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("password on deleted user: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteUser(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: err = %v, want ErrNotFound", err)
	}
}

func TestEnableKeepsTokens(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	if err := s.InsertToken(ctx, "th", a.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserStatus(ctx, a.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByTokenHash(ctx, "th"); err != nil {
		t.Fatalf("token revoked by enabling: %v", err)
	}
}
```

- [ ] **Step 4: Run the tests to verify they fail**

Run: `scripts/go test ./internal/store/`
Expected: FAIL to compile with `undefined: Open` and similar.

- [ ] **Step 5: Implement the store core**

`internal/store/store.go`:

```go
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
	db *sql.DB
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
	s := &Store{db: db}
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

func (s *Store) now() int64 { return time.Now().Unix() }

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
```

`internal/store/users.go`:

```go
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
)

// User is an account. Status is 1 for active and 0 for disabled.
type User struct {
	ID           int64
	Name         string
	PasswordHash string
	DisplayName  string
	Email        string
	Note         string
	IsAdmin      bool
	Status       int
	ABGuid       string
	CreatedAt    int64
}

const userCols = `u.id, u.name, u.password_hash, u.display_name, u.email, u.note, u.is_admin, u.status, u.ab_guid, u.created_at`

type scanner interface{ Scan(dest ...any) error }

func scanUser(row scanner) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.PasswordHash, &u.DisplayName, &u.Email, &u.Note, &u.IsAdmin, &u.Status, &u.ABGuid, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// newGUID returns a random version 4 UUID.
func newGUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// CreateUser adds an active user. It returns ErrConflict when the name is taken.
func (s *Store) CreateUser(ctx context.Context, name, passwordHash string, isAdmin bool) (*User, error) {
	guid, err := newGUID()
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (name, password_hash, is_admin, ab_guid, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, passwordHash, isAdmin, guid, s.now())
	if isConstraint(err) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

// UserByName looks a user up case-insensitively.
func (s *Store) UserByName(ctx context.Context, name string) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.name = ?`, name))
}

// UserByID looks a user up by primary key.
func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = ?`, id))
}

// ListUsers returns every user ordered by name.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users u ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, *u)
	}
	return users, rows.Err()
}

// CountUsers returns the number of users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// SetUserPassword replaces the password hash and revokes all of the user's tokens.
func (s *Store) SetUserPassword(ctx context.Context, id int64, hash string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id)
		return err
	})
}

// SetUserStatus enables (1) or disables (0) a user. Disabling revokes the user's tokens.
func (s *Store) SetUserStatus(ctx context.Context, id int64, status int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, id)); err != nil {
			return err
		}
		if status == 1 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id)
		return err
	})
}

// DeleteUser removes a user. Tokens and the address book go with it; devices are unbound.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id))
}

// InsertToken stores the hash of a newly issued access token.
func (s *Store) InsertToken(ctx context.Context, tokenHash string, userID int64, deviceID, deviceUUID string) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens (token_hash, user_id, device_id, device_uuid, created_at, last_used_at) VALUES (?, ?, ?, ?, ?, ?)`,
		tokenHash, userID, deviceID, deviceUUID, now, now)
	return err
}

// UserByTokenHash returns the owner of a token, or ErrNotFound.
func (s *Store) UserByTokenHash(ctx context.Context, tokenHash string) (*User, error) {
	var lastUsed int64
	row := s.db.QueryRowContext(ctx,
		`SELECT `+userCols+`, t.last_used_at FROM tokens t JOIN users u ON u.id = t.user_id WHERE t.token_hash = ?`, tokenHash)
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.PasswordHash, &u.DisplayName, &u.Email, &u.Note, &u.IsAdmin, &u.Status, &u.ABGuid, &u.CreatedAt, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Refresh at most hourly so that reads do not turn into a write per request.
	if now := s.now(); now-lastUsed > 3600 {
		if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE token_hash = ?`, now, tokenHash); err != nil {
			return nil, err
		}
	}
	return &u, nil
}

// DeleteToken revokes one token. Revoking an unknown token is not an error.
func (s *Store) DeleteToken(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE token_hash = ?`, tokenHash)
	return err
}
```

- [ ] **Step 6: Run the tests to verify they pass**

Run: `scripts/go test ./internal/store/`
Expected: `ok  	github.com/SecretNest/RustDesk-API-Server/internal/store`

- [ ] **Step 7: Commit**

```bash
git add scripts/go .gitignore go.mod go.sum internal/store docs
git commit -m "Add design docs, Go scaffold, and store for users and tokens"
```

---

### Task 2: Store for devices and the address book

**Files:**
- Create: `internal/store/devices.go`, `internal/store/ab.go`
- Test: `internal/store/devices_test.go`, `internal/store/ab_test.go`

**Interfaces:**
- Consumes: `Store`, `tx`, `now`, `affected`, `isConstraint`, `ErrNotFound`, `ErrConflict`, test helpers `newStore`, `mustUser`, `ctx` from Task 1.
- Produces:
  - `type Sysinfo struct { ID, UUID, Hostname, Username, OS, CPU, Memory, Version, InfoJSON string }`
  - `type Device struct { ID, UUID string; UserID *int64; UserName, Hostname, Username, OS, CPU, Memory, Version string; LastOnlineAt, CreatedAt int64 }`
  - `UpsertSysinfo(ctx, in Sysinfo) error` (ErrConflict on uuid mismatch)
  - `TouchDevice(ctx, id, uuid string) (known bool, err error)`
  - `BindDevice(ctx, id, uuid string, userID int64, hostname, os string) error` (ErrConflict on uuid mismatch)
  - `ListUserDevices(ctx, userID int64, offset, limit int) ([]Device, int, error)`
  - `ListDevices(ctx) ([]Device, error)`
  - `DeleteDevice(ctx, id string) error`, `UnbindDevice(ctx, id string) error`
  - `type Tag struct { Name string `json:"name"`; Color int64 `json:"color"` }`
  - `ListPeers(ctx, userID int64, offset, limit int) ([]json.RawMessage, int, error)`
  - `CountPeers(ctx, userID int64) (int, error)`, `HasPeer(ctx, userID int64, id string) (bool, error)`
  - `PutPeer(ctx, userID int64, id string, data map[string]any) error`
  - `UpdatePeer(ctx, userID int64, id string, patch map[string]any) error`
  - `DeletePeers(ctx, userID int64, ids []string) error`
  - `ListTags(ctx, userID int64) ([]Tag, error)`, `PutTag(ctx, userID int64, name string, color int64) error`
  - `SetTagColor(ctx, userID int64, name string, color int64) error`
  - `RenameTag(ctx, userID int64, oldName, newName string) error`
  - `DeleteTags(ctx, userID int64, names []string) error`

- [ ] **Step 1: Write the failing device tests**

`internal/store/devices_test.go`:

```go
package store

import (
	"errors"
	"testing"
)

func TestSysinfoAndTouch(t *testing.T) {
	s := newStore(t)

	known, err := s.TouchDevice(ctx, "100", "uuid-a")
	if err != nil || known {
		t.Fatalf("unknown device: known = %v, err = %v", known, err)
	}

	in := Sysinfo{ID: "100", UUID: "uuid-a", Hostname: "pc", Username: "al", OS: "Linux / Ubuntu", CPU: "c", Memory: "8GB", Version: "1.5.5", InfoJSON: `{"x":1}`}
	if err := s.UpsertSysinfo(ctx, in); err != nil {
		t.Fatal(err)
	}
	known, err = s.TouchDevice(ctx, "100", "uuid-a")
	if err != nil || !known {
		t.Fatalf("known device: known = %v, err = %v", known, err)
	}

	in.Hostname = "renamed"
	if err := s.UpsertSysinfo(ctx, in); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListDevices(ctx)
	if err != nil || len(all) != 1 || all[0].Hostname != "renamed" || all[0].UserID != nil || all[0].UserName != "" {
		t.Fatalf("ListDevices = %+v, %v", all, err)
	}
}

func TestUUIDMismatchIsRejected(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "real", Hostname: "pc", InfoJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "fake", Hostname: "evil", InfoJSON: "{}"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("sysinfo with wrong uuid: err = %v, want ErrConflict", err)
	}
	if err := s.BindDevice(ctx, "100", "fake", a.ID, "evil", "linux"); !errors.Is(err, ErrConflict) {
		t.Fatalf("bind with wrong uuid: err = %v, want ErrConflict", err)
	}
	// A wrong uuid must still report the ID as known, so the impostor is not asked for sysinfo.
	known, err := s.TouchDevice(ctx, "100", "fake")
	if err != nil || !known {
		t.Fatalf("touch with wrong uuid: known = %v, err = %v", known, err)
	}
	all, _ := s.ListDevices(ctx)
	if all[0].Hostname != "pc" || all[0].UserID != nil {
		t.Fatalf("record was modified: %+v", all[0])
	}
}

func TestBindAndListUserDevices(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)

	// Binding before any sysinfo creates the device from the login's device info.
	if err := s.BindDevice(ctx, "200", "u200", a.ID, "laptop", "windows"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "u100", Hostname: "pc", InfoJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "100", "u100", a.ID, "ignored", "ignored"); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "300", "u300", b.ID, "other", "linux"); err != nil {
		t.Fatal(err)
	}

	devs, total, err := s.ListUserDevices(ctx, a.ID, 0, 100)
	if err != nil || total != 2 || len(devs) != 2 {
		t.Fatalf("ListUserDevices = %+v, %d, %v", devs, total, err)
	}
	if devs[0].ID != "100" || devs[0].Hostname != "pc" || devs[0].UserName != "alice" {
		t.Fatalf("existing device was overwritten by bind: %+v", devs[0])
	}
	if devs[1].ID != "200" || devs[1].Hostname != "laptop" || devs[1].OS != "windows" {
		t.Fatalf("device created by bind: %+v", devs[1])
	}

	page, total, err := s.ListUserDevices(ctx, a.ID, 1, 1)
	if err != nil || total != 2 || len(page) != 1 || page[0].ID != "200" {
		t.Fatalf("second page = %+v, %d, %v", page, total, err)
	}

	// Logging in as another user on the same device moves it.
	if err := s.BindDevice(ctx, "100", "u100", b.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	_, total, _ = s.ListUserDevices(ctx, a.ID, 0, 100)
	if total != 1 {
		t.Fatalf("alice still has %d devices, want 1", total)
	}
}

func TestUnbindDeleteAndUserDeletion(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	for _, id := range []string{"1", "2", "3"} {
		if err := s.BindDevice(ctx, id, "u"+id, a.ID, "h", "linux"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UnbindDevice(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDevice(ctx, "2"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDevice(ctx, "2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: err = %v, want ErrNotFound", err)
	}
	if err := s.UnbindDevice(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unbind unknown: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteUser(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListDevices(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("devices after user deletion = %+v, %v", all, err)
	}
	for _, d := range all {
		if d.UserID != nil {
			t.Fatalf("device %s still bound after its user was deleted", d.ID)
		}
	}
}
```

- [ ] **Step 2: Write the failing address book tests**

`internal/store/ab_test.go`:

```go
package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func peerMaps(t *testing.T, raws []json.RawMessage) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(raws))
	for i, r := range raws {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func tagsOf(p map[string]any) []string {
	out := []string{}
	list, _ := p["tags"].([]any)
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

func TestPeersCRUD(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)

	put := func(uid int64, id string, data map[string]any) {
		t.Helper()
		if err := s.PutPeer(ctx, uid, id, data); err != nil {
			t.Fatal(err)
		}
	}
	put(a.ID, "222", map[string]any{"id": "222", "alias": "two", "tags": []any{"work"}, "rdpPort": "3389"})
	put(a.ID, "111", map[string]any{"id": "111", "hostname": "one"})
	put(b.ID, "999", map[string]any{"id": "999"})

	raws, total, err := s.ListPeers(ctx, a.ID, 0, 100)
	if err != nil || total != 2 {
		t.Fatalf("ListPeers total = %d, %v", total, err)
	}
	peers := peerMaps(t, raws)
	if peers[0]["id"] != "111" || peers[1]["id"] != "222" {
		t.Fatalf("not ordered by id: %v", peers)
	}
	if peers[1]["rdpPort"] != "3389" {
		t.Fatalf("unknown field was not preserved: %v", peers[1])
	}

	raws, total, _ = s.ListPeers(ctx, a.ID, 1, 1)
	if total != 2 || len(raws) != 1 || peerMaps(t, raws)[0]["id"] != "222" {
		t.Fatalf("pagination wrong: total = %d, page = %s", total, raws)
	}

	if err := s.UpdatePeer(ctx, a.ID, "222", map[string]any{"note": "n", "alias": "TWO"}); err != nil {
		t.Fatal(err)
	}
	raws, _, _ = s.ListPeers(ctx, a.ID, 1, 1)
	p := peerMaps(t, raws)[0]
	if p["alias"] != "TWO" || p["note"] != "n" || p["rdpPort"] != "3389" || !reflect.DeepEqual(tagsOf(p), []string{"work"}) {
		t.Fatalf("update did not merge: %v", p)
	}
	if err := s.UpdatePeer(ctx, a.ID, "nope", map[string]any{"note": "n"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown peer: err = %v, want ErrNotFound", err)
	}
	if err := s.UpdatePeer(ctx, b.ID, "222", map[string]any{"note": "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update through another user: err = %v, want ErrNotFound", err)
	}

	has, err := s.HasPeer(ctx, a.ID, "111")
	if err != nil || !has {
		t.Fatalf("HasPeer = %v, %v", has, err)
	}
	if err := s.DeletePeers(ctx, a.ID, []string{"111", "missing"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CountPeers(ctx, a.ID)
	if err != nil || n != 1 {
		t.Fatalf("CountPeers = %d, %v", n, err)
	}
	if n, _ := s.CountPeers(ctx, b.ID); n != 1 {
		t.Fatalf("bob's book was touched: %d peers", n)
	}
}

func TestEmptyListsAreNotNil(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	raws, total, err := s.ListPeers(ctx, a.ID, 0, 100)
	if err != nil || total != 0 || raws == nil {
		t.Fatalf("ListPeers = %v, %d, %v", raws, total, err)
	}
	tags, err := s.ListTags(ctx, a.ID)
	if err != nil || tags == nil {
		t.Fatalf("ListTags = %v, %v", tags, err)
	}
	devs, _, err := s.ListUserDevices(ctx, a.ID, 0, 100)
	if err != nil || devs == nil {
		t.Fatalf("ListUserDevices = %v, %v", devs, err)
	}
}

func TestTags(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	for name, color := range map[string]int64{"work": 1, "home": 2, "old": 3} {
		if err := s.PutTag(ctx, a.ID, name, color); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PutPeer(ctx, a.ID, "1", map[string]any{"id": "1", "tags": []any{"work", "old"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPeer(ctx, a.ID, "2", map[string]any{"id": "2"}); err != nil {
		t.Fatal(err)
	}

	if err := s.SetTagColor(ctx, a.ID, "home", 4294967295); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTagColor(ctx, a.ID, "nope", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("color of unknown tag: err = %v, want ErrNotFound", err)
	}
	if err := s.RenameTag(ctx, a.ID, "work", "office"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameTag(ctx, a.ID, "office", "home"); !errors.Is(err, ErrConflict) {
		t.Fatalf("rename onto existing tag: err = %v, want ErrConflict", err)
	}
	if err := s.RenameTag(ctx, a.ID, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown tag: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteTags(ctx, a.ID, []string{"old", "missing"}); err != nil {
		t.Fatal(err)
	}

	tags, err := s.ListTags(ctx, a.ID)
	want := []Tag{{Name: "home", Color: 4294967295}, {Name: "office", Color: 1}}
	if err != nil || !reflect.DeepEqual(tags, want) {
		t.Fatalf("ListTags = %+v, %v; want %+v", tags, err, want)
	}
	raws, _, _ := s.ListPeers(ctx, a.ID, 0, 100)
	peers := peerMaps(t, raws)
	if got := tagsOf(peers[0]); !reflect.DeepEqual(got, []string{"office"}) {
		t.Fatalf("peer 1 tags = %v, want [office]", got)
	}
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `scripts/go test ./internal/store/`
Expected: FAIL to compile with `undefined: Sysinfo`, `s.PutPeer undefined`, and similar.

- [ ] **Step 4: Implement devices**

`internal/store/devices.go`:

```go
package store

import (
	"context"
	"database/sql"
)

// Sysinfo is what a device reports about itself.
type Sysinfo struct {
	ID, UUID                                      string
	Hostname, Username, OS, CPU, Memory, Version string
	InfoJSON                                      string
}

// Device is a registered RustDesk installation. UserID is nil while unbound.
type Device struct {
	ID, UUID                                      string
	UserID                                        *int64
	UserName                                      string
	Hostname, Username, OS, CPU, Memory, Version string
	LastOnlineAt, CreatedAt                       int64
}

const deviceCols = `d.id, d.uuid, d.user_id, COALESCE(u.name, ''), d.hostname, d.username, d.os, d.cpu, d.memory, d.version, d.last_online_at, d.created_at`

func scanDevices(rows *sql.Rows) ([]Device, error) {
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var uid sql.NullInt64
		if err := rows.Scan(&d.ID, &d.UUID, &uid, &d.UserName, &d.Hostname, &d.Username, &d.OS, &d.CPU, &d.Memory, &d.Version, &d.LastOnlineAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			d.UserID = &uid.Int64
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// conflictIfUnchanged maps "the uuid guard blocked the write" to ErrConflict.
func conflictIfUnchanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// UpsertSysinfo records a device's self-reported details. A device that is already
// registered under a different uuid is left untouched and ErrConflict is returned.
func (s *Store) UpsertSysinfo(ctx context.Context, in Sysinfo) error {
	now := s.now()
	return conflictIfUnchanged(s.db.ExecContext(ctx,
		`INSERT INTO devices (id, uuid, hostname, username, os, cpu, memory, version, info_json, last_online_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   hostname = excluded.hostname, username = excluded.username, os = excluded.os, cpu = excluded.cpu,
		   memory = excluded.memory, version = excluded.version, info_json = excluded.info_json,
		   last_online_at = excluded.last_online_at
		 WHERE devices.uuid = excluded.uuid`,
		in.ID, in.UUID, in.Hostname, in.Username, in.OS, in.CPU, in.Memory, in.Version, in.InfoJSON, now, now))
}

// TouchDevice records a heartbeat. known reports whether the ID is registered at all,
// regardless of whether the uuid matched.
func (s *Store) TouchDevice(ctx context.Context, id, uuid string) (known bool, err error) {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET last_online_at = ? WHERE id = ? AND uuid = ?`, s.now(), id, uuid)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return false, err
	} else if n > 0 {
		return true, nil
	}
	var one int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM devices WHERE id = ?`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// BindDevice assigns a device to a user, creating it from hostname and os when it has
// not reported sysinfo yet. It returns ErrConflict when the uuid does not match.
func (s *Store) BindDevice(ctx context.Context, id, uuid string, userID int64, hostname, os string) error {
	now := s.now()
	return conflictIfUnchanged(s.db.ExecContext(ctx,
		`INSERT INTO devices (id, uuid, user_id, hostname, os, last_online_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id
		 WHERE devices.uuid = excluded.uuid`,
		id, uuid, userID, hostname, os, now, now))
}

// ListUserDevices returns one page of a user's devices ordered by ID, and the total count.
func (s *Store) ListUserDevices(ctx context.Context, userID int64, offset, limit int) ([]Device, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE user_id = ?`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+deviceCols+` FROM devices d LEFT JOIN users u ON u.id = d.user_id
		 WHERE d.user_id = ? ORDER BY d.id LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	devs, err := scanDevices(rows)
	return devs, total, err
}

// ListDevices returns every device, bound or not, ordered by ID.
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+deviceCols+` FROM devices d LEFT JOIN users u ON u.id = d.user_id ORDER BY d.id`)
	if err != nil {
		return nil, err
	}
	return scanDevices(rows)
}

// DeleteDevice forgets a device.
func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id))
}

// UnbindDevice detaches a device from its user.
func (s *Store) UnbindDevice(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE devices SET user_id = NULL WHERE id = ?`, id))
}
```

- [ ] **Step 5: Implement the address book**

`internal/store/ab.go`:

```go
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Tag is an address book tag with its display color (an ARGB integer chosen by the client).
type Tag struct {
	Name  string `json:"name"`
	Color int64  `json:"color"`
}

// ListPeers returns one page of a user's address book ordered by peer ID, and the total count.
// Each element is the peer's JSON object exactly as stored.
func (s *Store) ListPeers(ctx context.Context, userID int64, offset, limit int) ([]json.RawMessage, int, error) {
	total, err := s.CountPeers(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT data_json FROM ab_peers WHERE user_id = ? ORDER BY id LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, 0, err
		}
		out = append(out, json.RawMessage(data))
	}
	return out, total, rows.Err()
}

// CountPeers returns the number of peers in a user's address book.
func (s *Store) CountPeers(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ab_peers WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}

// HasPeer reports whether a peer is in a user's address book.
func (s *Store) HasPeer(ctx context.Context, userID int64, id string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// PutPeer adds a peer, replacing any existing peer with the same ID.
func (s *Store) PutPeer(ctx context.Context, userID int64, id string, data map[string]any) error {
	buf, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO ab_peers (user_id, id, data_json) VALUES (?, ?, ?)
		 ON CONFLICT(user_id, id) DO UPDATE SET data_json = excluded.data_json`, userID, id, string(buf))
	return err
}

// UpdatePeer overwrites the fields named in patch and leaves the others alone.
func (s *Store) UpdatePeer(ctx context.Context, userID int64, id string, patch map[string]any) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT data_json FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		data := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		for k, v := range patch {
			data[k] = v
		}
		data["id"] = id
		buf, err := json.Marshal(data)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ab_peers SET data_json = ? WHERE user_id = ? AND id = ?`, string(buf), userID, id)
		return err
	})
}

// DeletePeers removes peers; unknown IDs are ignored.
func (s *Store) DeletePeers(ctx context.Context, userID int64, ids []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListTags returns a user's tags ordered by name.
func (s *Store) ListTags(ctx context.Context, userID int64) ([]Tag, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, color FROM ab_tags WHERE user_id = ? ORDER BY name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.Name, &t.Color); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PutTag adds a tag, or updates its color when it already exists.
func (s *Store) PutTag(ctx context.Context, userID int64, name string, color int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ab_tags (user_id, name, color) VALUES (?, ?, ?)
		 ON CONFLICT(user_id, name) DO UPDATE SET color = excluded.color`, userID, name, color)
	return err
}

// SetTagColor changes an existing tag's color.
func (s *Store) SetTagColor(ctx context.Context, userID int64, name string, color int64) error {
	return affected(s.db.ExecContext(ctx, `UPDATE ab_tags SET color = ? WHERE user_id = ? AND name = ?`, color, userID, name))
}

// RenameTag renames a tag and rewrites it on every peer. It returns ErrConflict when
// newName is already a tag.
func (s *Store) RenameTag(ctx context.Context, userID int64, oldName, newName string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		err := affected(tx.ExecContext(ctx, `UPDATE ab_tags SET name = ? WHERE user_id = ? AND name = ?`, newName, userID, oldName))
		if isConstraint(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return rewritePeerTags(ctx, tx, userID, func(tag string) (string, bool) {
			if tag == oldName {
				return newName, true
			}
			return tag, true
		})
	})
}

// DeleteTags removes tags and strips them from every peer; unknown names are ignored.
func (s *Store) DeleteTags(ctx context.Context, userID int64, names []string) error {
	gone := map[string]bool{}
	for _, n := range names {
		gone[n] = true
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, n := range names {
			if _, err := tx.ExecContext(ctx, `DELETE FROM ab_tags WHERE user_id = ? AND name = ?`, userID, n); err != nil {
				return err
			}
		}
		return rewritePeerTags(ctx, tx, userID, func(tag string) (string, bool) { return tag, !gone[tag] })
	})
}

// rewritePeerTags maps every tag on every peer through fn; fn returns keep=false to drop a tag.
func rewritePeerTags(ctx context.Context, tx *sql.Tx, userID int64, fn func(tag string) (out string, keep bool)) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, data_json FROM ab_peers WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	// Read everything before writing: the transaction owns the only connection.
	type row struct{ id, data string }
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.data); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		data := map[string]any{}
		if err := json.Unmarshal([]byte(r.data), &data); err != nil {
			return err
		}
		old, ok := data["tags"].([]any)
		if !ok || len(old) == 0 {
			continue
		}
		tags := []any{}
		changed := false
		for _, v := range old {
			name, isString := v.(string)
			if !isString {
				tags = append(tags, v)
				continue
			}
			out, keep := fn(name)
			if !keep {
				changed = true
				continue
			}
			if out != name {
				changed = true
			}
			tags = append(tags, out)
		}
		if !changed {
			continue
		}
		data["tags"] = tags
		buf, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ab_peers SET data_json = ? WHERE user_id = ? AND id = ?`, string(buf), userID, r.id); err != nil {
			return err
		}
	}
	return nil
}
```

- [ ] **Step 6: Run the tests to verify they pass**

Run: `scripts/go test ./internal/store/`
Expected: `ok`

- [ ] **Step 7: Commit**

```bash
git add internal/store
git commit -m "Add store for devices and the personal address book"
```

---

### Task 3: Auth helpers

**Files:**
- Create: `internal/auth/password.go`, `internal/auth/token.go`, `internal/auth/throttle.go`
- Test: `internal/auth/auth_test.go`

**Interfaces:**
- Produces:
  - `auth.ValidatePassword(pw string) error` (message is user-facing)
  - `auth.HashPassword(pw string) (string, error)`, `auth.CheckPassword(hash, pw string) bool`
  - `auth.NewToken() (token, hash string, err error)`, `auth.HashToken(token string) string`
  - `auth.NewThrottle(max int, lock time.Duration, now func() time.Time) *Throttle`
  - `(*Throttle).Locked(name string) bool`, `.Fail(name string)`, `.Reset(name string)`

- [ ] **Step 1: Write the failing tests**

`internal/auth/auth_test.go`:

```go
package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		pw string
		ok bool
	}{
		{"", false},
		{"1234567", false},
		{"12345678", true},
		{strings.Repeat("a", 72), true},
		{strings.Repeat("a", 73), false},
		{strings.Repeat("é", 37), false}, // 74 bytes: the limit is bytes, not characters
	}
	for _, c := range cases {
		if err := ValidatePassword(c.pw); (err == nil) != c.ok {
			t.Errorf("ValidatePassword(%d bytes) = %v, want ok = %v", len(c.pw), err, c.ok)
		}
	}
}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if h == "correct horse" || !CheckPassword(h, "correct horse") {
		t.Fatal("hash does not verify")
	}
	if CheckPassword(h, "wrong horse") || CheckPassword("not-a-hash", "x") || CheckPassword(h, strings.Repeat("a", 100)) {
		t.Fatal("a wrong password verified")
	}
	if _, err := HashPassword(strings.Repeat("a", 73)); err == nil {
		t.Fatal("hashing an over-long password must fail, not truncate")
	}
}

func TestTokens(t *testing.T) {
	tok, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	tok2, _, _ := NewToken()
	if len(tok) < 40 || tok == tok2 {
		t.Fatalf("weak tokens: %q %q", tok, tok2)
	}
	if hash == tok || hash != HashToken(tok) || len(hash) != 64 {
		t.Fatalf("hash mismatch: %q", hash)
	}
}

func TestThrottle(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })

	th.Fail("Alice")
	th.Fail("alice")
	if th.Locked("alice") {
		t.Fatal("locked before reaching the limit")
	}
	th.Fail("ALICE")
	if !th.Locked("alice") || !th.Locked("Alice") {
		t.Fatal("not locked after 3 failures (names are case-insensitive)")
	}
	if th.Locked("bob") {
		t.Fatal("another user was locked")
	}

	now = now.Add(61 * time.Second)
	if th.Locked("alice") {
		t.Fatal("still locked after the lock period")
	}

	th.Fail("alice")
	th.Fail("alice")
	th.Reset("alice")
	th.Fail("alice")
	th.Fail("alice")
	if th.Locked("alice") {
		t.Fatal("Reset did not clear the failure count")
	}
}

func TestThrottleIsBounded(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })
	for i := 0; i < 3*maxEntries; i++ {
		th.Fail(fmt.Sprintf("user-%d", i))
	}
	if n := len(th.entries); n > maxEntries {
		t.Fatalf("throttle tracks %d names, want at most %d", n, maxEntries)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `scripts/go test ./internal/auth/`
Expected: FAIL to compile with `undefined: ValidatePassword` and similar.

- [ ] **Step 3: Implement**

`internal/auth/password.go`:

```go
// Package auth holds password, token, and login-throttling helpers.
package auth

import (
	"errors"

	"golang.org/x/crypto/bcrypt"
)

const (
	minPasswordBytes = 8
	maxPasswordBytes = 72 // bcrypt ignores everything past 72 bytes, so longer input is refused.
)

// ValidatePassword returns a user-facing error when pw is not acceptable as a new password.
func ValidatePassword(pw string) error {
	if len(pw) < minPasswordBytes {
		return errors.New("Password must be at least 8 characters")
	}
	if len(pw) > maxPasswordBytes {
		return errors.New("Password must be at most 72 bytes")
	}
	return nil
}

// HashPassword returns a bcrypt hash of pw.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// CheckPassword reports whether pw matches hash.
func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}
```

`internal/auth/token.go`:

```go
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// NewToken returns a random access token and the hash under which it is stored.
func NewToken() (token, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b[:])
	return token, HashToken(token), nil
}

// HashToken returns the hex SHA-256 of token. Tokens are high-entropy, so a fast hash is enough.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
```

`internal/auth/throttle.go`:

```go
package auth

import (
	"strings"
	"sync"
	"time"
)

// maxEntries bounds memory when failures arrive for many distinct names.
const maxEntries = 10000

type throttleEntry struct {
	fails int
	last  time.Time
	until time.Time
}

// Throttle locks a user name for a while after repeated failed logins.
type Throttle struct {
	mu      sync.Mutex
	max     int
	lock    time.Duration
	now     func() time.Time
	entries map[string]*throttleEntry
}

// NewThrottle locks a name for lock after max consecutive failures.
func NewThrottle(max int, lock time.Duration, now func() time.Time) *Throttle {
	return &Throttle{max: max, lock: lock, now: now, entries: map[string]*throttleEntry{}}
}

// Locked reports whether logins for name are currently refused.
func (t *Throttle) Locked(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[strings.ToLower(name)]
	return e != nil && t.now().Before(e.until)
}

// Fail records a failed login for name.
func (t *Throttle) Fail(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	key := strings.ToLower(name)
	e := t.entries[key]
	if e == nil {
		if len(t.entries) >= maxEntries {
			t.prune(now)
		}
		e = &throttleEntry{}
		t.entries[key] = e
	}
	e.fails++
	e.last = now
	if e.fails >= t.max {
		e.fails = 0
		e.until = now.Add(t.lock)
	}
}

// Reset forgets failures for name after a successful login.
func (t *Throttle) Reset(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, strings.ToLower(name))
}

// prune drops entries that are neither locked nor recently failed; if that frees
// nothing, it drops everything rather than grow without bound.
func (t *Throttle) prune(now time.Time) {
	for k, e := range t.entries {
		if now.After(e.until) && now.Sub(e.last) > t.lock {
			delete(t.entries, k)
		}
	}
	if len(t.entries) >= maxEntries {
		t.entries = map[string]*throttleEntry{}
	}
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `scripts/go test ./internal/auth/`
Expected: `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/auth
git commit -m "Add password, token, and login throttle helpers"
```

---

### Task 4: Server core and account endpoints

**Files:**
- Create: `internal/server/server.go`, `internal/server/account.go`
- Test: `internal/server/server_test.go`, `internal/server/account_test.go`

**Interfaces:**
- Consumes: everything produced by Tasks 1 to 3.
- Produces:
  - `server.Options{ Store *store.Store; MaxPeersPerAB int; Logger *slog.Logger }`
  - `server.New(o Options) *Server`, `(*Server).Handler() http.Handler`
  - unexported helpers used by later tasks: `writeJSON(w, status, v)`, `writeError(w, status, msg)`, `ok(w)`, `readJSON(w, r, dst) bool`, `(s *Server) fail(w, err)`, `(s *Server) authed(h authedHandler) http.HandlerFunc` with `type authedHandler func(http.ResponseWriter, *http.Request, *store.User)`, `page(r) (offset, limit int)`, `toPayload(u *store.User) userPayload`, `(s *Server) bind(ctx, u, id, uuid, hostname, os)`
  - test helpers: `newEnv(t) *env`, `(e *env) addUser(name, pw string, admin bool) *store.User`, `(e *env) login(name, pw string) string`, `(e *env) do(method, path, token string, body any) (*http.Response, []byte)`, `obj(t, b) map[string]any`
  - `(s *Server) routes()` calls `s.accountRoutes()`; Tasks 5 to 7 each add one line to it.

- [ ] **Step 1: Write the test helpers and core tests**

`internal/server/server_test.go`:

```go
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

const testPassword = "password1"

type env struct {
	t   *testing.T
	st  *store.Store
	srv *httptest.Server
}

func newEnvWith(t *testing.T, maxPeers int) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{Store: st, MaxPeersPerAB: maxPeers, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); st.Close() })
	return &env{t: t, st: st, srv: srv}
}

func newEnv(t *testing.T) *env { return newEnvWith(t, 0) }

func (e *env) addUser(name, pw string, admin bool) *store.User {
	e.t.Helper()
	h, err := auth.HashPassword(pw)
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := e.st.CreateUser(context.Background(), name, h, admin)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// do sends a request. body may be nil (no body), a string (sent verbatim), or any value (sent as JSON).
func (e *env) do(method, path, token string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, out
}

func (e *env) login(name, pw string) string {
	e.t.Helper()
	resp, body := e.do("POST", "/api/login", "", map[string]any{"username": name, "password": pw, "type": "account"})
	if resp.StatusCode != 200 {
		e.t.Fatalf("login as %s: %d %s", name, resp.StatusCode, body)
	}
	return obj(e.t, body)["access_token"].(string)
}

func obj(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("response is not a JSON object: %q", b)
	}
	return m
}

// wantError asserts a JSON error response with the given status.
func wantError(t *testing.T, resp *http.Response, body []byte, status int) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, status, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if msg, _ := obj(t, body)["error"].(string); msg == "" {
		t.Fatalf("no error message in %s", body)
	}
}

// wantOK asserts an action endpoint's success: 200 with an empty body.
func wantOK(t *testing.T, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode != 200 || len(body) != 0 {
		t.Fatalf("want 200 with empty body, got %d %q", resp.StatusCode, body)
	}
}

func TestUnknownAPIPathsReturnJSON(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/nope"},
		{"POST", "/api/ab/nope"},
		{"GET", "/api/login"},          // wrong method on a real path
		{"POST", "/api/login-options"}, // wrong method on a real path
		{"GET", "/api/"},
	} {
		resp, body := e.do(c.method, c.path, "", nil)
		wantError(t, resp, body, 404)
	}
}

func TestAuthRequired(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	for _, token := range []string{"", "garbage"} {
		resp, body := e.do("POST", "/api/currentUser", token, map[string]any{})
		wantError(t, resp, body, 401)
	}
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/currentUser", nil)
	req.Header.Set("Authorization", "Basic abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("non-bearer scheme: status = %d, want 401", resp.StatusCode)
	}
}

func TestPage(t *testing.T) {
	cases := []struct {
		query         string
		offset, limit int
	}{
		{"", 0, 100},
		{"current=1&pageSize=100", 0, 100},
		{"current=3&pageSize=20", 40, 20},
		{"current=0&pageSize=0", 0, 100},
		{"current=-5&pageSize=-1", 0, 100},
		{"current=abc&pageSize=xyz", 0, 100},
		{"current=2&pageSize=100000000", 1000, 1000},
		{"current=99999999999999999999&pageSize=10", 0, 10},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/peers?"+c.query, nil)
		offset, limit := page(r)
		if offset != c.offset || limit != c.limit {
			t.Errorf("page(%q) = %d, %d; want %d, %d", c.query, offset, limit, c.offset, c.limit)
		}
	}
}
```

- [ ] **Step 2: Write the failing account tests**

`internal/server/account_test.go`:

```go
package server

import (
	"context"
	"strings"
	"testing"
)

func TestLoginOptions(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("GET", "/api/login-options", "", nil)
	if resp.StatusCode != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("got %d %q, want 200 []", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
}

func TestLoginSuccess(t *testing.T) {
	e := newEnv(t)
	e.addUser("Alice", testPassword, true)
	resp, body := e.do("POST", "/api/login", "", map[string]any{
		"username": "alice", "password": testPassword, "id": "123456", "uuid": "dXVpZA==",
		"autoLogin": true, "type": "account",
		"deviceInfo": map[string]any{"os": "linux", "type": "client", "name": "box"},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, body %s", resp.StatusCode, body)
	}
	m := obj(t, body)
	if m["type"] != "access_token" || m["access_token"] == "" {
		t.Fatalf("bad login response: %s", body)
	}
	user := m["user"].(map[string]any)
	if user["name"] != "Alice" || user["is_admin"] != true || user["status"] != float64(1) {
		t.Fatalf("bad user payload: %v", user)
	}
	for _, key := range []string{"display_name", "avatar", "email", "note"} {
		if _, isString := user[key].(string); !isString {
			t.Fatalf("user.%s missing or not a string: %v", key, user)
		}
	}

	// The device that logged in is now bound to the user.
	devs, total, err := e.st.ListUserDevices(context.Background(), 1, 0, 10)
	if err != nil || total != 1 || devs[0].ID != "123456" || devs[0].Hostname != "box" {
		t.Fatalf("device not bound: %+v, %d, %v", devs, total, err)
	}
}

func TestLoginFailures(t *testing.T) {
	e := newEnv(t)
	u := e.addUser("alice", testPassword, false)

	resp, body := e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": "wrong-password"})
	wantError(t, resp, body, 401)
	wrongPassword := obj(t, body)["error"]

	resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "nobody", "password": testPassword})
	wantError(t, resp, body, 401)
	if obj(t, body)["error"] != wrongPassword {
		t.Fatal("unknown user and wrong password must be indistinguishable")
	}

	resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": testPassword, "type": "email_code"})
	wantError(t, resp, body, 400)

	for _, bad := range []string{"not json", "[1,2]", `{"username": 5}`, strings.Repeat("x", 2<<20)} {
		resp, body = e.do("POST", "/api/login", "", bad)
		wantError(t, resp, body, 400)
	}

	if err := e.st.SetUserStatus(context.Background(), u.ID, 0); err != nil {
		t.Fatal(err)
	}
	resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": testPassword})
	wantError(t, resp, body, 401)
}

func TestLoginThrottle(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	for i := 0; i < 5; i++ {
		resp, body := e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": "wrong-password"})
		wantError(t, resp, body, 401)
	}
	resp, body := e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": testPassword})
	wantError(t, resp, body, 429)
}

func TestCurrentUserAndLogout(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	token := e.login("alice", testPassword)

	resp, body := e.do("POST", "/api/currentUser", token, map[string]any{"id": "777", "uuid": "dQ=="})
	if resp.StatusCode != 200 || obj(t, body)["name"] != "alice" {
		t.Fatalf("currentUser: %d %s", resp.StatusCode, body)
	}
	if _, total, _ := e.st.ListUserDevices(context.Background(), 1, 0, 10); total != 1 {
		t.Fatalf("currentUser did not bind the device: %d devices", total)
	}

	// The client may also call it with no body at all.
	resp, body = e.do("POST", "/api/currentUser", token, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("currentUser without body: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do("POST", "/api/logout", token, map[string]any{"id": "777", "uuid": "dQ=="})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/currentUser", token, map[string]any{})
	wantError(t, resp, body, 401)
}

func TestDisabledUserTokenStopsWorking(t *testing.T) {
	e := newEnv(t)
	u := e.addUser("alice", testPassword, false)
	token := e.login("alice", testPassword)
	if err := e.st.SetUserStatus(context.Background(), u.ID, 0); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do("POST", "/api/currentUser", token, map[string]any{})
	wantError(t, resp, body, 401)
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `scripts/go test ./internal/server/`
Expected: FAIL to compile with `undefined: New`, `undefined: page`, and similar.

- [ ] **Step 4: Implement the server core**

`internal/server/server.go`:

```go
// Package server implements the HTTP API that the RustDesk client talks to,
// plus a small administration API and page.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// maxBody caps every request body the server reads.
const maxBody = 1 << 20

// Options configures a Server.
type Options struct {
	Store         *store.Store
	MaxPeersPerAB int // 0 means unlimited
	Logger        *slog.Logger
}

// Server holds the HTTP handlers.
type Server struct {
	st       *store.Store
	maxPeers int
	log      *slog.Logger
	throttle *auth.Throttle
	mux      *http.ServeMux
}

// New builds a Server.
func New(o Options) *Server {
	s := &Server{
		st:       o.Store,
		maxPeers: o.MaxPeersPerAB,
		log:      o.Logger,
		throttle: auth.NewThrottle(5, 5*time.Minute, time.Now),
		mux:      http.NewServeMux(),
	}
	s.routes()
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	// Catch-all: anything under /api/ that no other pattern claims, including a known
	// path with the wrong method, gets a JSON 404 and never an HTML or plain-text page.
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "Not found")
	})
	s.accountRoutes()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ok writes the success response of an action endpoint: 200 with an empty body.
func ok(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) }

// readJSON decodes the request body into dst. On failure it writes a 400 and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return false
	}
	return true
}

// readOptionalJSON is readJSON for endpoints whose body may be absent.
func readOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return false
	}
	return true
}

// fail logs an unexpected error and hides its details from the caller.
func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("internal error", "err", err)
	writeError(w, http.StatusInternalServerError, "Internal server error")
}

type authedHandler func(http.ResponseWriter, *http.Request, *store.User)

func bearer(r *http.Request) string {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		return ""
	}
	return token
}

// authed requires a valid token belonging to an active user.
func (s *Server) authed(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearer(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		u, err := s.st.UserByTokenHash(r.Context(), auth.HashToken(token))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		if u.Status != 1 {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		h(w, r, u)
	}
}

// page reads the client's 1-based pagination parameters, tolerating missing or absurd values.
func page(r *http.Request) (offset, limit int) {
	q := r.URL.Query()
	current, _ := strconv.Atoi(q.Get("current"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if current < 1 || current > 1_000_000 {
		current = 1
	}
	if size < 1 {
		size = 100
	}
	if size > 1000 {
		size = 1000
	}
	return (current - 1) * size, size
}

// bind attaches the calling device to the user. Failures are logged, never returned:
// a login must not fail because the device record could not be updated.
func (s *Server) bind(ctx context.Context, u *store.User, id, uuid, hostname, os string) {
	if id == "" || uuid == "" {
		return
	}
	err := s.st.BindDevice(ctx, id, uuid, u.ID, hostname, os)
	if errors.Is(err, store.ErrConflict) {
		s.log.Warn("device not bound: ID is registered with a different uuid", "id", id, "user", u.Name)
	} else if err != nil {
		s.log.Error("bind device", "id", id, "err", err)
	}
}
```

- [ ] **Step 5: Implement the account endpoints**

`internal/server/account.go`:

```go
package server

import (
	"errors"
	"net/http"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// dummyHash is compared against when the user does not exist, so that a login attempt
// costs the same whether or not the name is valid.
var dummyHash = func() string {
	h, err := auth.HashPassword("placeholder-password")
	if err != nil {
		panic(err)
	}
	return h
}()

func (s *Server) accountRoutes() {
	s.mux.HandleFunc("GET /api/login-options", s.loginOptions)
	s.mux.HandleFunc("POST /api/login", s.login)
	s.mux.HandleFunc("POST /api/currentUser", s.authed(s.currentUser))
	s.mux.HandleFunc("POST /api/logout", s.authed(s.logout))
}

// userPayload is the user object the client expects.
type userPayload struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	Email       string `json:"email"`
	Note        string `json:"note"`
	Status      int    `json:"status"`
	IsAdmin     bool   `json:"is_admin"`
}

func toPayload(u *store.User) userPayload {
	return userPayload{Name: u.Name, DisplayName: u.DisplayName, Email: u.Email, Note: u.Note, Status: u.Status, IsAdmin: u.IsAdmin}
}

// loginOptions lists third-party login methods. There are none.
func (s *Server) loginOptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []string{})
}

type loginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	ID         string `json:"id"`
	UUID       string `json:"uuid"`
	Type       string `json:"type"`
	DeviceInfo struct {
		OS   string `json:"os"`
		Name string `json:"name"`
	} `json:"deviceInfo"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Type != "" && req.Type != "account" {
		writeError(w, http.StatusBadRequest, "Unsupported login type")
		return
	}
	if s.throttle.Locked(req.Username) {
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts, try again later")
		return
	}
	u, err := s.st.UserByName(r.Context(), req.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	hash := dummyHash
	if u != nil {
		hash = u.PasswordHash
	}
	if !auth.CheckPassword(hash, req.Password) || u == nil {
		s.throttle.Fail(req.Username)
		writeError(w, http.StatusUnauthorized, "Invalid username or password")
		return
	}
	if u.Status != 1 {
		writeError(w, http.StatusUnauthorized, "Account is disabled")
		return
	}
	s.throttle.Reset(req.Username)

	token, tokenHash, err := auth.NewToken()
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.st.InsertToken(r.Context(), tokenHash, u.ID, req.ID, req.UUID); err != nil {
		s.fail(w, err)
		return
	}
	s.bind(r.Context(), u, req.ID, req.UUID, req.DeviceInfo.Name, req.DeviceInfo.OS)
	writeJSON(w, http.StatusOK, map[string]any{"type": "access_token", "access_token": token, "user": toPayload(u)})
}

type deviceRef struct {
	ID   string `json:"id"`
	UUID string `json:"uuid"`
}

func (s *Server) currentUser(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req deviceRef
	if !readOptionalJSON(w, r, &req) {
		return
	}
	s.bind(r.Context(), u, req.ID, req.UUID, "", "")
	writeJSON(w, http.StatusOK, toPayload(u))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, u *store.User) {
	if err := s.st.DeleteToken(r.Context(), auth.HashToken(bearer(r))); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}
```

- [ ] **Step 6: Run the tests to verify they pass**

Run: `scripts/go test ./internal/server/`
Expected: `ok`

- [ ] **Step 7: Commit**

```bash
git add internal/server
git commit -m "Add HTTP server core and account endpoints"
```

---

### Task 5: Address book endpoints

**Files:**
- Create: `internal/server/ab.go`
- Modify: `internal/server/server.go` (add `s.abRoutes()` to `routes()`)
- Test: `internal/server/ab_test.go`

**Interfaces:**
- Consumes: `authed`, `authedHandler`, `readJSON`, `writeJSON`, `writeError`, `ok`, `page`, `fail`, `s.maxPeers`; store address book functions from Task 2; test helpers from Task 4.
- Produces: `(s *Server) abRoutes()`.

- [ ] **Step 1: Write the failing tests**

`internal/server/ab_test.go`:

```go
package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// abEnv returns an environment with users alice and bob, alice's token, and alice's guid.
func abEnv(t *testing.T, maxPeers int) (e *env, token, guid string) {
	t.Helper()
	e = newEnvWith(t, maxPeers)
	a := e.addUser("alice", testPassword, false)
	e.addUser("bob", testPassword, false)
	return e, e.login("alice", testPassword), a.ABGuid
}

func (e *env) peers(token, guid string) (total float64, peers []map[string]any) {
	e.t.Helper()
	resp, body := e.do("POST", "/api/ab/peers?current=1&pageSize=100&ab="+guid, token, nil)
	if resp.StatusCode != 200 {
		e.t.Fatalf("list peers: %d %s", resp.StatusCode, body)
	}
	var out struct {
		Total float64          `json:"total"`
		Data  []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatal(err)
	}
	if out.Data == nil {
		e.t.Fatalf("data is null or missing: %s", body)
	}
	return out.Total, out.Data
}

func TestABBootstrapEndpoints(t *testing.T) {
	e, token, guid := abEnv(t, 0)

	resp, body := e.do("POST", "/api/ab/personal", token, nil)
	if resp.StatusCode != 200 || obj(t, body)["guid"] != guid {
		t.Fatalf("personal: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do("POST", "/api/ab/settings", token, nil)
	if resp.StatusCode != 200 || obj(t, body)["max_peer_one_ab"] != float64(0) {
		t.Fatalf("settings: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do("POST", "/api/ab/shared/profiles?current=1&pageSize=100", token, nil)
	m := obj(t, body)
	if list, isList := m["data"].([]any); resp.StatusCode != 200 || m["total"] != float64(0) || !isList || len(list) != 0 {
		t.Fatalf("shared profiles: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do("POST", "/api/ab/tags/"+guid, token, nil)
	if resp.StatusCode != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("empty tags: %d %q, want []", resp.StatusCode, body)
	}
	if total, peers := e.peers(token, guid); total != 0 || len(peers) != 0 {
		t.Fatalf("empty book: total = %v, peers = %v", total, peers)
	}

	for _, path := range []string{"/api/ab/personal", "/api/ab/settings", "/api/ab/peers?ab=" + guid, "/api/ab/tags/" + guid} {
		resp, body = e.do("POST", path, "", nil)
		wantError(t, resp, body, 401)
		// The surveyed project registered these as GET; the client sends POST.
		resp, body = e.do("GET", path, token, nil)
		wantError(t, resp, body, 404)
	}
}

func TestABScenario(t *testing.T) {
	e, token, guid := abEnv(t, 0)

	resp, body := e.do("POST", "/api/ab/tag/add/"+guid, token, map[string]any{"name": "work", "color": 4278190335})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{
		"id": "123456789", "hash": "h", "username": "al", "hostname": "pc", "platform": "Linux",
		"alias": "", "tags": []string{"work"}, "note": "", "forceAlwaysRelay": "false", "rdpPort": "", "rdpUsername": "",
	})
	wantOK(t, resp, body)

	resp, body = e.do("PUT", "/api/ab/peer/update/"+guid, token, map[string]any{"id": "123456789", "alias": "Office PC"})
	wantOK(t, resp, body)
	resp, body = e.do("PUT", "/api/ab/peer/update/"+guid, token, map[string]any{"id": "123456789", "note": "second floor"})
	wantOK(t, resp, body)

	total, peers := e.peers(token, guid)
	if total != 1 || len(peers) != 1 {
		t.Fatalf("total = %v, peers = %v", total, peers)
	}
	p := peers[0]
	if p["id"] != "123456789" || p["alias"] != "Office PC" || p["note"] != "second floor" || p["hostname"] != "pc" || p["hash"] != "h" {
		t.Fatalf("peer after updates: %v", p)
	}

	resp, body = e.do("PUT", "/api/ab/tag/rename/"+guid, token, map[string]any{"old": "work", "new": "office"})
	wantOK(t, resp, body)
	resp, body = e.do("PUT", "/api/ab/tag/update/"+guid, token, map[string]any{"name": "office", "color": 7})
	wantOK(t, resp, body)

	resp, body = e.do("POST", "/api/ab/tags/"+guid, token, nil)
	var tags []map[string]any
	if err := json.Unmarshal(body, &tags); err != nil || resp.StatusCode != 200 {
		t.Fatalf("tags: %d %s", resp.StatusCode, body)
	}
	if len(tags) != 1 || tags[0]["name"] != "office" || tags[0]["color"] != float64(7) {
		t.Fatalf("tags = %v", tags)
	}
	_, peers = e.peers(token, guid)
	if got := peers[0]["tags"].([]any); len(got) != 1 || got[0] != "office" {
		t.Fatalf("rename did not reach the peer: %v", got)
	}

	resp, body = e.do("DELETE", "/api/ab/tag/"+guid, token, []string{"office"})
	wantOK(t, resp, body)
	_, peers = e.peers(token, guid)
	if got := peers[0]["tags"].([]any); len(got) != 0 {
		t.Fatalf("deleted tag still on the peer: %v", got)
	}

	resp, body = e.do("DELETE", "/api/ab/peer/"+guid, token, []string{"123456789"})
	wantOK(t, resp, body)
	if total, _ := e.peers(token, guid); total != 0 {
		t.Fatalf("peer not deleted, total = %v", total)
	}
}

func TestABIsPrivate(t *testing.T) {
	e, aliceToken, aliceGuid := abEnv(t, 0)
	bobToken := e.login("bob", testPassword)

	resp, body := e.do("POST", "/api/ab/peer/add/"+aliceGuid, aliceToken, map[string]any{"id": "1"})
	wantOK(t, resp, body)

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/ab/peers?ab=" + aliceGuid, nil},
		{"POST", "/api/ab/tags/" + aliceGuid, nil},
		{"POST", "/api/ab/peer/add/" + aliceGuid, map[string]any{"id": "2"}},
		{"PUT", "/api/ab/peer/update/" + aliceGuid, map[string]any{"id": "1", "alias": "x"}},
		{"DELETE", "/api/ab/peer/" + aliceGuid, []string{"1"}},
		{"POST", "/api/ab/tag/add/" + aliceGuid, map[string]any{"name": "t", "color": 1}},
		{"PUT", "/api/ab/tag/rename/" + aliceGuid, map[string]any{"old": "t", "new": "u"}},
		{"PUT", "/api/ab/tag/update/" + aliceGuid, map[string]any{"name": "t", "color": 2}},
		{"DELETE", "/api/ab/tag/" + aliceGuid, []string{"t"}},
	} {
		resp, body := e.do(c.method, c.path, bobToken, c.body)
		wantError(t, resp, body, 403)
	}
	if total, _ := e.peers(aliceToken, aliceGuid); total != 1 {
		t.Fatalf("alice's book changed: total = %v", total)
	}
	// A missing ab parameter must not fall through to somebody's book.
	resp, body = e.do("POST", "/api/ab/peers", bobToken, nil)
	wantError(t, resp, body, 403)
}

func TestABBadInput(t *testing.T) {
	e, token, guid := abEnv(t, 0)
	resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "1"})
	wantOK(t, resp, body)

	for _, c := range []struct {
		method, path string
		body         any
		status       int
	}{
		{"POST", "/api/ab/peer/add/" + guid, "not json", 400},
		{"POST", "/api/ab/peer/add/" + guid, "[]", 400},
		{"POST", "/api/ab/peer/add/" + guid, "null", 400},
		{"POST", "/api/ab/peer/add/" + guid, map[string]any{"alias": "no id"}, 400},
		{"POST", "/api/ab/peer/add/" + guid, map[string]any{"id": 5}, 400},
		{"POST", "/api/ab/peer/add/" + guid, map[string]any{"id": "2", "tags": "work"}, 400},
		{"POST", "/api/ab/peer/add/" + guid, map[string]any{"id": "2", "tags": []any{1, 2}}, 400},
		{"POST", "/api/ab/peer/add/" + guid, strings.Repeat("x", 2<<20), 400},
		{"PUT", "/api/ab/peer/update/" + guid, map[string]any{"alias": "no id"}, 400},
		{"PUT", "/api/ab/peer/update/" + guid, map[string]any{"id": "1", "tags": 7}, 400},
		{"PUT", "/api/ab/peer/update/" + guid, map[string]any{"id": "missing", "alias": "x"}, 404},
		{"DELETE", "/api/ab/peer/" + guid, map[string]any{"id": "1"}, 400},
		{"POST", "/api/ab/tag/add/" + guid, map[string]any{"name": "", "color": 1}, 400},
		{"POST", "/api/ab/tag/add/" + guid, map[string]any{"name": "t", "color": "red"}, 400},
		{"PUT", "/api/ab/tag/rename/" + guid, map[string]any{"old": "missing", "new": "x"}, 404},
		{"PUT", "/api/ab/tag/rename/" + guid, map[string]any{"old": "a", "new": ""}, 400},
		{"PUT", "/api/ab/tag/update/" + guid, map[string]any{"name": "missing", "color": 1}, 404},
		{"DELETE", "/api/ab/tag/" + guid, "\"t\"", 400},
	} {
		resp, body := e.do(c.method, c.path, token, c.body)
		if resp.StatusCode != c.status {
			t.Errorf("%s %s with %v: status = %d, want %d (%s)", c.method, c.path, c.body, resp.StatusCode, c.status, body)
			continue
		}
		wantError(t, resp, body, c.status)
	}
	if total, _ := e.peers(token, guid); total != 1 {
		t.Fatalf("bad input changed the book: total = %v", total)
	}
}

func TestABRenameOntoExistingTag(t *testing.T) {
	e, token, guid := abEnv(t, 0)
	for _, name := range []string{"a", "b"} {
		resp, body := e.do("POST", "/api/ab/tag/add/"+guid, token, map[string]any{"name": name, "color": 1})
		wantOK(t, resp, body)
	}
	resp, body := e.do("PUT", "/api/ab/tag/rename/"+guid, token, map[string]any{"old": "a", "new": "b"})
	wantError(t, resp, body, 409)
}

func TestABPeerLimit(t *testing.T) {
	e, token, guid := abEnv(t, 2)
	resp, body := e.do("POST", "/api/ab/settings", token, nil)
	if obj(t, body)["max_peer_one_ab"] != float64(2) {
		t.Fatalf("settings: %d %s", resp.StatusCode, body)
	}
	for _, id := range []string{"1", "2"} {
		resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": id})
		wantOK(t, resp, body)
	}
	resp, body = e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "3"})
	wantError(t, resp, body, 400)
	// Re-adding an existing peer is a replacement, not growth, so it stays allowed.
	resp, body = e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "2", "alias": "again"})
	wantOK(t, resp, body)
}

func TestABPagination(t *testing.T) {
	e, token, guid := abEnv(t, 0)
	for _, id := range []string{"1", "2", "3"} {
		resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": id})
		wantOK(t, resp, body)
	}
	resp, body := e.do("POST", "/api/ab/peers?current=2&pageSize=2&ab="+guid, token, nil)
	m := obj(t, body)
	data := m["data"].([]any)
	if resp.StatusCode != 200 || m["total"] != float64(3) || len(data) != 1 {
		t.Fatalf("page 2: %d %s", resp.StatusCode, body)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `scripts/go test ./internal/server/`
Expected: FAIL; the address book tests get 404 because no route is registered.

- [ ] **Step 3: Implement**

In `internal/server/server.go`, extend `routes()`:

```go
	s.accountRoutes()
	s.abRoutes()
```

`internal/server/ab.go`:

```go
package server

import (
	"errors"
	"net/http"

	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

const abForbidden = "Address book not found or not accessible"

func (s *Server) abRoutes() {
	s.mux.HandleFunc("POST /api/ab/settings", s.authed(s.abSettings))
	s.mux.HandleFunc("POST /api/ab/personal", s.authed(s.abPersonal))
	s.mux.HandleFunc("POST /api/ab/shared/profiles", s.authed(s.abSharedProfiles))
	s.mux.HandleFunc("POST /api/ab/peers", s.authed(s.abPeers))
	s.mux.HandleFunc("POST /api/ab/tags/{guid}", s.authed(ownBook(s.abTags)))
	s.mux.HandleFunc("POST /api/ab/peer/add/{guid}", s.authed(ownBook(s.abPeerAdd)))
	s.mux.HandleFunc("PUT /api/ab/peer/update/{guid}", s.authed(ownBook(s.abPeerUpdate)))
	s.mux.HandleFunc("DELETE /api/ab/peer/{guid}", s.authed(ownBook(s.abPeerDelete)))
	s.mux.HandleFunc("POST /api/ab/tag/add/{guid}", s.authed(ownBook(s.abTagAdd)))
	s.mux.HandleFunc("PUT /api/ab/tag/rename/{guid}", s.authed(ownBook(s.abTagRename)))
	s.mux.HandleFunc("PUT /api/ab/tag/update/{guid}", s.authed(ownBook(s.abTagUpdate)))
	s.mux.HandleFunc("DELETE /api/ab/tag/{guid}", s.authed(ownBook(s.abTagDelete)))
}

// ownBook rejects requests whose {guid} is not the caller's own address book.
func ownBook(h authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if r.PathValue("guid") != u.ABGuid {
			writeError(w, http.StatusForbidden, abForbidden)
			return
		}
		h(w, r, u)
	}
}

func (s *Server) abSettings(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]int{"max_peer_one_ab": s.maxPeers})
}

func (s *Server) abPersonal(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]string{"guid": u.ABGuid})
}

// abSharedProfiles lists shared address books. There are none.
func (s *Server) abSharedProfiles(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 0, "data": []any{}})
}

func (s *Server) abPeers(w http.ResponseWriter, r *http.Request, u *store.User) {
	if r.URL.Query().Get("ab") != u.ABGuid {
		writeError(w, http.StatusForbidden, abForbidden)
		return
	}
	offset, limit := page(r)
	peers, total, err := s.st.ListPeers(r.Context(), u.ID, offset, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "data": peers})
}

func (s *Server) abTags(w http.ResponseWriter, r *http.Request, u *store.User) {
	tags, err := s.st.ListTags(r.Context(), u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tags)
}

// readPeer decodes a peer object and validates the fields the server relies on.
func readPeer(w http.ResponseWriter, r *http.Request) (id string, data map[string]any, valid bool) {
	if !readJSON(w, r, &data) {
		return "", nil, false
	}
	id, _ = data["id"].(string)
	if id == "" {
		writeError(w, http.StatusBadRequest, "Missing peer id")
		return "", nil, false
	}
	if tags, present := data["tags"]; present {
		list, isList := tags.([]any)
		if !isList {
			writeError(w, http.StatusBadRequest, "tags must be a list of strings")
			return "", nil, false
		}
		for _, tag := range list {
			if _, isString := tag.(string); !isString {
				writeError(w, http.StatusBadRequest, "tags must be a list of strings")
				return "", nil, false
			}
		}
	}
	return id, data, true
}

func (s *Server) abPeerAdd(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, data, valid := readPeer(w, r)
	if !valid {
		return
	}
	if s.maxPeers > 0 {
		exists, err := s.st.HasPeer(r.Context(), u.ID, id)
		if err != nil {
			s.fail(w, err)
			return
		}
		count, err := s.st.CountPeers(r.Context(), u.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if !exists && count >= s.maxPeers {
			// The client translates this key into its own "too many devices" message.
			writeError(w, http.StatusBadRequest, "exceed_max_devices")
			return
		}
	}
	if _, present := data["tags"]; !present {
		data["tags"] = []any{}
	}
	if err := s.st.PutPeer(r.Context(), u.ID, id, data); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abPeerUpdate(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, patch, valid := readPeer(w, r)
	if !valid {
		return
	}
	err := s.st.UpdatePeer(r.Context(), u.ID, id, patch)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Peer not found")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abPeerDelete(w http.ResponseWriter, r *http.Request, u *store.User) {
	var ids []string
	if !readJSON(w, r, &ids) {
		return
	}
	if err := s.st.DeletePeers(r.Context(), u.ID, ids); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagAdd(w http.ResponseWriter, r *http.Request, u *store.User) {
	var tag store.Tag
	if !readJSON(w, r, &tag) {
		return
	}
	if tag.Name == "" {
		writeError(w, http.StatusBadRequest, "Missing tag name")
		return
	}
	if err := s.st.PutTag(r.Context(), u.ID, tag.Name, tag.Color); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagRename(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Old == "" || req.New == "" {
		writeError(w, http.StatusBadRequest, "Missing tag name")
		return
	}
	err := s.st.RenameTag(r.Context(), u.ID, req.Old, req.New)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "Tag not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "Tag already exists")
	case err != nil:
		s.fail(w, err)
	default:
		ok(w)
	}
}

func (s *Server) abTagUpdate(w http.ResponseWriter, r *http.Request, u *store.User) {
	var tag store.Tag
	if !readJSON(w, r, &tag) {
		return
	}
	err := s.st.SetTagColor(r.Context(), u.ID, tag.Name, tag.Color)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Tag not found")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagDelete(w http.ResponseWriter, r *http.Request, u *store.User) {
	var names []string
	if !readJSON(w, r, &names) {
		return
	}
	if err := s.st.DeleteTags(r.Context(), u.ID, names); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `scripts/go test ./internal/server/`
Expected: `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/server
git commit -m "Add personal address book endpoints"
```

---

### Task 6: Device endpoints and ignored endpoints

**Files:**
- Create: `internal/server/devices.go`
- Modify: `internal/server/server.go` (add `s.deviceRoutes()` to `routes()`)
- Test: `internal/server/devices_test.go`

**Interfaces:**
- Consumes: helpers from Task 4, store device functions from Task 2, `toPayload`.
- Produces: `(s *Server) deviceRoutes()`.

- [ ] **Step 1: Write the failing tests**

`internal/server/devices_test.go`:

```go
package server

import (
	"strings"
	"testing"
)

func sysinfoBody(id, uuid, hostname string) map[string]any {
	return map[string]any{
		"id": id, "uuid": uuid, "version": "1.5.5", "hostname": hostname, "username": "al",
		"os": "Linux / Ubuntu 26.04", "cpu": "Some CPU, 3GHz, 8/4 cores", "memory": "15.5GB",
	}
}

func TestHeartbeatAndSysinfo(t *testing.T) {
	e := newEnv(t)

	// Unknown device: the server asks for sysinfo and echoes modified_at.
	resp, body := e.do("POST", "/api/heartbeat", "", map[string]any{"id": "100", "uuid": "dTEwMA==", "ver": 1005005, "modified_at": 42})
	m := obj(t, body)
	if resp.StatusCode != 200 || m["sysinfo"] != true || m["modified_at"] != float64(42) {
		t.Fatalf("first heartbeat: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "dTEwMA==", "pc"))
	if resp.StatusCode != 200 || string(body) != "SYSINFO_UPDATED" {
		t.Fatalf("sysinfo: %d %q, want the exact text SYSINFO_UPDATED", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("sysinfo Content-Type = %q", ct)
	}

	resp, body = e.do("POST", "/api/heartbeat", "", map[string]any{"id": "100", "uuid": "dTEwMA==", "ver": 1005005, "modified_at": 0})
	m = obj(t, body)
	if _, asked := m["sysinfo"]; resp.StatusCode != 200 || asked {
		t.Fatalf("second heartbeat still asks for sysinfo: %s", body)
	}

	resp, body = e.do("POST", "/api/sysinfo_ver", "", nil)
	if resp.StatusCode != 200 || len(body) == 0 || strings.HasPrefix(string(body), "{") {
		t.Fatalf("sysinfo_ver: %d %q, want a plain version string", resp.StatusCode, body)
	}
}

func TestSysinfoBadInput(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []any{"not json", "[]", map[string]any{"uuid": "u"}, map[string]any{"id": "1"}, map[string]any{"id": 1, "uuid": "u"}} {
		resp, body := e.do("POST", "/api/sysinfo", "", bad)
		wantError(t, resp, body, 400)
	}
	// Non-string detail fields are tolerated and stored as empty.
	resp, body := e.do("POST", "/api/sysinfo", "", map[string]any{"id": "1", "uuid": "u", "hostname": 5, "os": nil})
	if resp.StatusCode != 200 || string(body) != "SYSINFO_UPDATED" {
		t.Fatalf("odd field types: %d %q", resp.StatusCode, body)
	}
	for _, bad := range []any{"not json", "[]"} {
		resp, body := e.do("POST", "/api/heartbeat", "", bad)
		wantError(t, resp, body, 400)
	}
	resp, body = e.do("POST", "/api/heartbeat", "", map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("heartbeat without id: %d %s", resp.StatusCode, body)
	}
}

func TestSysinfoCannotHijackAnID(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "real", "pc"))
	resp, body := e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "fake", "evil"))
	wantError(t, resp, body, 403)
	// The impostor's heartbeat must not be told to upload sysinfo over and over.
	resp, body = e.do("POST", "/api/heartbeat", "", map[string]any{"id": "100", "uuid": "fake"})
	if _, asked := obj(t, body)["sysinfo"]; resp.StatusCode != 200 || asked {
		t.Fatalf("impostor heartbeat: %d %s", resp.StatusCode, body)
	}
}

func TestMyDevices(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	e.addUser("bob", testPassword, false)

	e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "u100", "alice-pc"))
	e.do("POST", "/api/sysinfo", "", sysinfoBody("200", "u200", "bob-pc"))
	e.do("POST", "/api/sysinfo", "", sysinfoBody("300", "u300", "nobody-pc"))

	login := func(name, id, uuid string) string {
		resp, body := e.do("POST", "/api/login", "", map[string]any{"username": name, "password": testPassword, "id": id, "uuid": uuid, "type": "account"})
		if resp.StatusCode != 200 {
			t.Fatalf("login: %d %s", resp.StatusCode, body)
		}
		return obj(t, body)["access_token"].(string)
	}
	alice := login("alice", "100", "u100")
	login("bob", "200", "u200")

	resp, body := e.do("GET", "/api/peers?current=1&pageSize=100&accessible=&status=1", alice, nil)
	m := obj(t, body)
	data := m["data"].([]any)
	if resp.StatusCode != 200 || m["total"] != float64(1) || len(data) != 1 {
		t.Fatalf("alice must see exactly her own device: %d %s", resp.StatusCode, body)
	}
	d := data[0].(map[string]any)
	info := d["info"].(map[string]any)
	if d["id"] != "100" || d["user"] != "alice" || d["user_name"] != "alice" || d["status"] != float64(1) {
		t.Fatalf("device payload: %v", d)
	}
	if info["device_name"] != "alice-pc" || info["username"] != "al" || info["os"] != "Linux / Ubuntu 26.04" {
		t.Fatalf("device info: %v", info)
	}
	for _, key := range []string{"device_group_name", "note"} {
		if _, isString := d[key].(string); !isString {
			t.Fatalf("%s missing or not a string: %v", key, d)
		}
	}

	resp, body = e.do("GET", "/api/users?current=1&pageSize=100&accessible=&status=1", alice, nil)
	m = obj(t, body)
	users := m["data"].([]any)
	if resp.StatusCode != 200 || m["total"] != float64(1) || users[0].(map[string]any)["name"] != "alice" {
		t.Fatalf("users: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do("GET", "/api/device-group/accessible?current=1&pageSize=100", alice, nil)
	m = obj(t, body)
	if list, isList := m["data"].([]any); resp.StatusCode != 200 || m["total"] != float64(0) || !isList || len(list) != 0 {
		t.Fatalf("device groups: %d %s", resp.StatusCode, body)
	}

	for _, path := range []string{"/api/peers", "/api/users", "/api/device-group/accessible"} {
		resp, body := e.do("GET", path, "", nil)
		wantError(t, resp, body, 401)
	}
}

func TestIgnoredEndpoints(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/audit/conn"},
		{"POST", "/api/audit/file"},
		{"POST", "/api/audit/alarm"},
		{"PUT", "/api/audit"},
		{"POST", "/api/record?type=new&file=a.webm"},
	} {
		resp, body := e.do(c.method, c.path, "", map[string]any{"id": "1"})
		wantOK(t, resp, body)
	}
	resp, body := e.do("POST", "/api/oidc/auth", "", map[string]any{"op": "github"})
	wantError(t, resp, body, 400)
	resp, body = e.do("GET", "/api/oidc/auth-query?code=x&id=1&uuid=u", "", nil)
	wantError(t, resp, body, 400)
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `scripts/go test ./internal/server/`
Expected: FAIL; device tests get 404.

- [ ] **Step 3: Implement**

In `internal/server/server.go`, extend `routes()`:

```go
	s.accountRoutes()
	s.abRoutes()
	s.deviceRoutes()
```

`internal/server/devices.go`:

```go
package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// sysinfoVersion is what /api/sysinfo_ver reports. The client re-uploads sysinfo when it changes.
const sysinfoVersion = "1"

func (s *Server) deviceRoutes() {
	s.mux.HandleFunc("POST /api/heartbeat", s.heartbeat)
	s.mux.HandleFunc("POST /api/sysinfo", s.sysinfo)
	s.mux.HandleFunc("POST /api/sysinfo_ver", s.sysinfoVer)
	s.mux.HandleFunc("GET /api/peers", s.authed(s.myDevices))
	s.mux.HandleFunc("GET /api/users", s.authed(s.accessibleUsers))
	s.mux.HandleFunc("GET /api/device-group/accessible", s.authed(s.deviceGroups))

	// Features this server does not provide. The client calls these on its own, so they
	// must answer in a shape it can parse.
	s.mux.HandleFunc("/api/audit", discard)
	s.mux.HandleFunc("/api/audit/{kind}", discard)
	s.mux.HandleFunc("POST /api/record", discard)
	s.mux.HandleFunc("POST /api/oidc/auth", noOIDC)
	s.mux.HandleFunc("GET /api/oidc/auth-query", noOIDC)
}

func discard(w http.ResponseWriter, r *http.Request) { ok(w) }

func noOIDC(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusBadRequest, "OIDC is not supported")
}

func writeText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(text))
}

// heartbeat is sent by every device, without a token, whether or not anyone is logged in.
func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string `json:"id"`
		UUID       string `json:"uuid"`
		ModifiedAt int64  `json:"modified_at"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	resp := map[string]any{"modified_at": req.ModifiedAt}
	if req.ID != "" {
		known, err := s.st.TouchDevice(r.Context(), req.ID, req.UUID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if !known {
			resp["sysinfo"] = true // ask the device to upload its details
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// sysinfo is sent by a device, without a token, to describe itself.
func (s *Server) sysinfo(w http.ResponseWriter, r *http.Request) {
	var raw map[string]any
	if !readJSON(w, r, &raw) {
		return
	}
	str := func(key string) string {
		v, _ := raw[key].(string)
		return v
	}
	in := store.Sysinfo{
		ID: str("id"), UUID: str("uuid"), Hostname: str("hostname"), Username: str("username"),
		OS: str("os"), CPU: str("cpu"), Memory: str("memory"), Version: str("version"),
	}
	if in.ID == "" || in.UUID == "" {
		writeError(w, http.StatusBadRequest, "Missing id or uuid")
		return
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		s.fail(w, err)
		return
	}
	in.InfoJSON = string(buf)

	err = s.st.UpsertSysinfo(r.Context(), in)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusForbidden, "This ID is registered to another device")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeText(w, "SYSINFO_UPDATED")
}

func (s *Server) sysinfoVer(w http.ResponseWriter, r *http.Request) {
	writeText(w, sysinfoVersion)
}

// devicePayload is the device object the client's device list expects.
type devicePayload struct {
	ID              string            `json:"id"`
	Info            map[string]string `json:"info"`
	Status          int               `json:"status"`
	User            string            `json:"user"`
	UserName        string            `json:"user_name"`
	DeviceGroupName string            `json:"device_group_name"`
	Note            string            `json:"note"`
}

// myDevices lists the devices bound to the caller.
func (s *Server) myDevices(w http.ResponseWriter, r *http.Request, u *store.User) {
	offset, limit := page(r)
	devs, total, err := s.st.ListUserDevices(r.Context(), u.ID, offset, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	data := make([]devicePayload, 0, len(devs))
	for _, d := range devs {
		data = append(data, devicePayload{
			ID:       d.ID,
			Info:     map[string]string{"username": d.Username, "os": d.OS, "device_name": d.Hostname},
			Status:   1,
			User:     u.Name,
			UserName: u.Name,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "data": data})
}

// accessibleUsers lists the users whose devices the caller may see: only the caller.
func (s *Server) accessibleUsers(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 1, "data": []userPayload{toPayload(u)}})
}

// deviceGroups lists device groups. There are none.
func (s *Server) deviceGroups(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 0, "data": []any{}})
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `scripts/go test ./internal/server/`
Expected: `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/server
git commit -m "Add device registration, my-devices list, and stubs for unsupported features"
```

---

### Task 7: Admin API, self password change, and admin page

**Files:**
- Create: `internal/server/admin.go`, `internal/server/web/index.html`, `internal/server/web/app.js`, `internal/server/web/style.css`
- Modify: `internal/server/server.go` (add `s.adminRoutes()` to `routes()`)
- Test: `internal/server/admin_test.go`

**Interfaces:**
- Consumes: helpers from Task 4; `auth.ValidatePassword`, `auth.HashPassword`, `auth.CheckPassword`; store user and device functions.
- Produces: `(s *Server) adminRoutes()`, `validUserName(name string) bool`.

Admin API (all JSON, all require an admin token unless noted):

| Method and path | Request | Response |
|---|---|---|
| `GET /api/admin/users` | — | `[{id, name, is_admin, status, created_at}]` |
| `POST /api/admin/users` | `{name, password, is_admin}` | the created user object |
| `PUT /api/admin/users/{id}/password` | `{password}` | 200 empty |
| `PUT /api/admin/users/{id}/status` | `{status}` (0 or 1) | 200 empty |
| `DELETE /api/admin/users/{id}` | — | 200 empty |
| `GET /api/admin/devices` | — | `[{id, hostname, username, os, version, user, last_online_at}]` |
| `POST /api/admin/devices/{id}/unbind` | — | 200 empty |
| `DELETE /api/admin/devices/{id}` | — | 200 empty |
| `PUT /api/self/password` (any logged-in user) | `{old_password, new_password}` | 200 empty; revokes all of the user's tokens |

An admin cannot disable or delete their own account, which guarantees at least one active admin always exists.

- [ ] **Step 1: Write the failing tests**

`internal/server/admin_test.go`:

```go
package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func adminEnv(t *testing.T) (e *env, adminToken, userToken string) {
	t.Helper()
	e = newEnv(t)
	e.addUser("root", testPassword, true)
	e.addUser("alice", testPassword, false)
	return e, e.login("root", testPassword), e.login("alice", testPassword)
}

func list(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(body, &out); err != nil || out == nil {
		t.Fatalf("response is not a JSON array: %s", body)
	}
	return out
}

func TestAdminRequiresAdmin(t *testing.T) {
	e, _, userToken := adminEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/admin/users"},
		{"POST", "/api/admin/users"},
		{"PUT", "/api/admin/users/1/password"},
		{"PUT", "/api/admin/users/1/status"},
		{"DELETE", "/api/admin/users/1"},
		{"GET", "/api/admin/devices"},
		{"POST", "/api/admin/devices/1/unbind"},
		{"DELETE", "/api/admin/devices/1"},
	} {
		resp, body := e.do(c.method, c.path, userToken, map[string]any{})
		wantError(t, resp, body, 403)
		resp, body = e.do(c.method, c.path, "", map[string]any{})
		wantError(t, resp, body, 401)
	}
}

func TestAdminUserLifecycle(t *testing.T) {
	e, admin, _ := adminEnv(t)

	resp, body := e.do("POST", "/api/admin/users", admin, map[string]any{"name": "carol", "password": "carolpass1", "is_admin": false})
	if resp.StatusCode != 200 {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	created := obj(t, body)
	if created["name"] != "carol" || created["is_admin"] != false || created["status"] != float64(1) {
		t.Fatalf("created user: %v", created)
	}
	if _, leaked := created["password_hash"]; leaked {
		t.Fatal("password hash leaked")
	}
	id := int(created["id"].(float64))
	carol := e.login("carol", "carolpass1")

	resp, body = e.do("GET", "/api/admin/users", admin, nil)
	if users := list(t, body); resp.StatusCode != 200 || len(users) != 3 {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "password") {
		t.Fatalf("user list mentions passwords: %s", body)
	}

	resp, body = e.do("PUT", fmt.Sprintf("/api/admin/users/%d/password", id), admin, map[string]any{"password": "carolpass2"})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/currentUser", carol, nil)
	wantError(t, resp, body, 401) // old session revoked
	carol = e.login("carol", "carolpass2")

	resp, body = e.do("PUT", fmt.Sprintf("/api/admin/users/%d/status", id), admin, map[string]any{"status": 0})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/currentUser", carol, nil)
	wantError(t, resp, body, 401)
	resp, body = e.do("PUT", fmt.Sprintf("/api/admin/users/%d/status", id), admin, map[string]any{"status": 1})
	wantOK(t, resp, body)
	e.login("carol", "carolpass2")

	resp, body = e.do("DELETE", fmt.Sprintf("/api/admin/users/%d", id), admin, nil)
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "carol", "password": "carolpass2"})
	wantError(t, resp, body, 401)
	resp, body = e.do("DELETE", fmt.Sprintf("/api/admin/users/%d", id), admin, nil)
	wantError(t, resp, body, 404)
}

func TestAdminUserValidation(t *testing.T) {
	e, admin, _ := adminEnv(t)
	long := strings.Repeat("a", 73)
	for _, c := range []struct {
		body   any
		status int
	}{
		{map[string]any{"name": "", "password": "password1"}, 400},
		{map[string]any{"name": "has space", "password": "password1"}, 400},
		{map[string]any{"name": "<script>", "password": "password1"}, 400},
		{map[string]any{"name": strings.Repeat("n", 65), "password": "password1"}, 400},
		{map[string]any{"name": "dave", "password": "short"}, 400},
		{map[string]any{"name": "dave", "password": long}, 400},
		{map[string]any{"name": "ALICE", "password": "password1"}, 409},
		{"not json", 400},
	} {
		resp, body := e.do("POST", "/api/admin/users", admin, c.body)
		if resp.StatusCode != c.status {
			t.Errorf("create %v: status = %d, want %d (%s)", c.body, resp.StatusCode, c.status, body)
			continue
		}
		wantError(t, resp, body, c.status)
	}
	resp, body := e.do("PUT", "/api/admin/users/2/password", admin, map[string]any{"password": long})
	wantError(t, resp, body, 400)
	resp, body = e.do("PUT", "/api/admin/users/2/status", admin, map[string]any{"status": 7})
	wantError(t, resp, body, 400)
	resp, body = e.do("PUT", "/api/admin/users/999/password", admin, map[string]any{"password": "password1"})
	wantError(t, resp, body, 404)
	resp, body = e.do("PUT", "/api/admin/users/abc/password", admin, map[string]any{"password": "password1"})
	wantError(t, resp, body, 404)
}

func TestAdminCannotLockThemselvesOut(t *testing.T) {
	e, admin, _ := adminEnv(t)
	resp, body := e.do("DELETE", "/api/admin/users/1", admin, nil)
	wantError(t, resp, body, 400)
	resp, body = e.do("PUT", "/api/admin/users/1/status", admin, map[string]any{"status": 0})
	wantError(t, resp, body, 400)
	resp, body = e.do("GET", "/api/admin/users", admin, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("admin lost access: %d %s", resp.StatusCode, body)
	}
}

func TestAdminDevices(t *testing.T) {
	e, admin, _ := adminEnv(t)
	e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "u100", "<img src=x onerror=alert(1)>"))
	e.do("POST", "/api/sysinfo", "", sysinfoBody("200", "u200", "unbound-pc"))
	e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": testPassword, "id": "100", "uuid": "u100"})

	resp, body := e.do("GET", "/api/admin/devices", admin, nil)
	devs := list(t, body)
	if resp.StatusCode != 200 || len(devs) != 2 {
		t.Fatalf("devices: %d %s", resp.StatusCode, body)
	}
	if devs[0]["id"] != "100" || devs[0]["user"] != "alice" || devs[1]["user"] != "" {
		t.Fatalf("device owners: %v", devs)
	}
	for _, key := range []string{"hostname", "username", "os", "version", "last_online_at"} {
		if _, present := devs[0][key]; !present {
			t.Fatalf("device is missing %s: %v", key, devs[0])
		}
	}

	resp, body = e.do("POST", "/api/admin/devices/100/unbind", admin, nil)
	wantOK(t, resp, body)
	_, body = e.do("GET", "/api/admin/devices", admin, nil)
	if list(t, body)[0]["user"] != "" {
		t.Fatal("device still bound after unbind")
	}
	resp, body = e.do("DELETE", "/api/admin/devices/200", admin, nil)
	wantOK(t, resp, body)
	resp, body = e.do("DELETE", "/api/admin/devices/200", admin, nil)
	wantError(t, resp, body, 404)
	resp, body = e.do("POST", "/api/admin/devices/nope/unbind", admin, nil)
	wantError(t, resp, body, 404)
}

func TestSelfPasswordChange(t *testing.T) {
	e, _, user := adminEnv(t)
	resp, body := e.do("PUT", "/api/self/password", user, map[string]any{"old_password": "wrong-password", "new_password": "newpassword1"})
	wantError(t, resp, body, 400)
	resp, body = e.do("PUT", "/api/self/password", user, map[string]any{"old_password": testPassword, "new_password": "short"})
	wantError(t, resp, body, 400)
	resp, body = e.do("PUT", "/api/self/password", "", map[string]any{"old_password": testPassword, "new_password": "newpassword1"})
	wantError(t, resp, body, 401)

	resp, body = e.do("PUT", "/api/self/password", user, map[string]any{"old_password": testPassword, "new_password": "newpassword1"})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/currentUser", user, nil)
	wantError(t, resp, body, 401) // every session is revoked, including this one
	e.login("alice", "newpassword1")
}

func TestAdminPage(t *testing.T) {
	e := newEnv(t)
	for path, contentType := range map[string]string{
		"/admin":           "text/html; charset=utf-8",
		"/admin/app.js":    "text/javascript; charset=utf-8",
		"/admin/style.css": "text/css; charset=utf-8",
	} {
		resp, body := e.do("GET", path, "", nil)
		if resp.StatusCode != 200 || len(body) == 0 {
			t.Fatalf("%s: %d, %d bytes", path, resp.StatusCode, len(body))
		}
		if ct := resp.Header.Get("Content-Type"); ct != contentType {
			t.Errorf("%s Content-Type = %q, want %q", path, ct, contentType)
		}
		// Device details come from unauthenticated clients. The policy forbids inline
		// script, so even a rendering mistake cannot become script execution.
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe-inline") {
			t.Errorf("%s Content-Security-Policy = %q", path, csp)
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s is missing X-Content-Type-Options", path)
		}
	}

	_, js := e.do("GET", "/admin/app.js", "", nil)
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"} {
		if strings.Contains(string(js), sink) {
			t.Errorf("app.js uses %s; untrusted device strings must go through textContent", sink)
		}
	}
	_, html := e.do("GET", "/admin", "", nil)
	if strings.Contains(string(html), "<script>") || strings.Contains(string(html), "onclick=") {
		t.Error("index.html contains inline script, which the Content-Security-Policy blocks")
	}

	resp, _ := e.do("GET", "/", "", nil)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/admin" {
		t.Fatalf("/ must redirect to /admin, got %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = e.do("GET", "/admin/nope.js", "", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown admin asset: %d, want 404", resp.StatusCode)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `scripts/go test ./internal/server/`
Expected: FAIL; admin tests get 404.

- [ ] **Step 3: Implement the admin API**

In `internal/server/server.go`, extend `routes()`:

```go
	s.accountRoutes()
	s.abRoutes()
	s.deviceRoutes()
	s.adminRoutes()
```

`internal/server/admin.go`:

```go
package server

import (
	"embed"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

//go:embed web/index.html web/app.js web/style.css
var web embed.FS

var userNamePattern = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

func validUserName(name string) bool { return userNamePattern.MatchString(name) }

func (s *Server) adminRoutes() {
	s.mux.HandleFunc("GET /api/admin/users", s.admin(s.adminListUsers))
	s.mux.HandleFunc("POST /api/admin/users", s.admin(s.adminCreateUser))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/password", s.admin(s.adminSetPassword))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/status", s.admin(s.adminSetStatus))
	s.mux.HandleFunc("DELETE /api/admin/users/{id}", s.admin(s.adminDeleteUser))
	s.mux.HandleFunc("GET /api/admin/devices", s.admin(s.adminListDevices))
	s.mux.HandleFunc("POST /api/admin/devices/{id}/unbind", s.admin(s.adminUnbindDevice))
	s.mux.HandleFunc("DELETE /api/admin/devices/{id}", s.admin(s.adminDeleteDevice))
	s.mux.HandleFunc("PUT /api/self/password", s.authed(s.selfPassword))

	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin", http.StatusFound)
	})
	s.mux.HandleFunc("GET /admin", asset("web/index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /admin/app.js", asset("web/app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /admin/style.css", asset("web/style.css", "text/css; charset=utf-8"))
}

// asset serves one embedded file with headers that forbid inline script and framing.
func asset(name, contentType string) http.HandlerFunc {
	data, err := web.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache")
		w.Write(data)
	}
}

// admin requires a valid token belonging to an administrator.
func (s *Server) admin(h authedHandler) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if !u.IsAdmin {
			writeError(w, http.StatusForbidden, "Admin required!")
			return
		}
		h(w, r, u)
	})
}

type adminUser struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	IsAdmin   bool   `json:"is_admin"`
	Status    int    `json:"status"`
	CreatedAt int64  `json:"created_at"`
}

func toAdminUser(u *store.User) adminUser {
	return adminUser{ID: u.ID, Name: u.Name, IsAdmin: u.IsAdmin, Status: u.Status, CreatedAt: u.CreatedAt}
}

// pathUserID parses {id}. On failure it writes a 404 and returns false.
func pathUserID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "User not found")
		return 0, false
	}
	return id, true
}

// finish writes the outcome of a store call that may report a missing row.
func (s *Server) finish(w http.ResponseWriter, err error, missing string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, missing)
	case err != nil:
		s.fail(w, err)
	default:
		ok(w)
	}
}

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request, _ *store.User) {
	users, err := s.st.ListUsers(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]adminUser, 0, len(users))
	for i := range users {
		out = append(out, toAdminUser(&users[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request, _ *store.User) {
	var req struct {
		Name     string `json:"name"`
		Password string `json:"password"`
		IsAdmin  bool   `json:"is_admin"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !validUserName(req.Name) {
		writeError(w, http.StatusBadRequest, "User name must be 1 to 64 characters: letters, digits, and . _ @ -")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	u, err := s.st.CreateUser(r.Context(), req.Name, hash, req.IsAdmin)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "User name is already taken")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdminUser(u))
}

func (s *Server) adminSetPassword(w http.ResponseWriter, r *http.Request, _ *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.finish(w, s.st.SetUserPassword(r.Context(), id, hash), "User not found")
}

func (s *Server) adminSetStatus(w http.ResponseWriter, r *http.Request, me *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	var req struct {
		Status *int `json:"status"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Status == nil || (*req.Status != 0 && *req.Status != 1) {
		writeError(w, http.StatusBadRequest, "status must be 0 or 1")
		return
	}
	if id == me.ID && *req.Status == 0 {
		writeError(w, http.StatusBadRequest, "You cannot disable your own account")
		return
	}
	s.finish(w, s.st.SetUserStatus(r.Context(), id, *req.Status), "User not found")
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request, me *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	if id == me.ID {
		writeError(w, http.StatusBadRequest, "You cannot delete your own account")
		return
	}
	s.finish(w, s.st.DeleteUser(r.Context(), id), "User not found")
}

type adminDevice struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Username     string `json:"username"`
	OS           string `json:"os"`
	Version      string `json:"version"`
	User         string `json:"user"`
	LastOnlineAt int64  `json:"last_online_at"`
}

func (s *Server) adminListDevices(w http.ResponseWriter, r *http.Request, _ *store.User) {
	devs, err := s.st.ListDevices(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]adminDevice, 0, len(devs))
	for _, d := range devs {
		out = append(out, adminDevice{ID: d.ID, Hostname: d.Hostname, Username: d.Username, OS: d.OS, Version: d.Version, User: d.UserName, LastOnlineAt: d.LastOnlineAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminUnbindDevice(w http.ResponseWriter, r *http.Request, _ *store.User) {
	s.finish(w, s.st.UnbindDevice(r.Context(), r.PathValue("id")), "Device not found")
}

func (s *Server) adminDeleteDevice(w http.ResponseWriter, r *http.Request, _ *store.User) {
	s.finish(w, s.st.DeleteDevice(r.Context(), r.PathValue("id")), "Device not found")
}

// selfPassword lets any logged-in user change their own password.
func (s *Server) selfPassword(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !auth.CheckPassword(u.PasswordHash, req.OldPassword) {
		writeError(w, http.StatusBadRequest, "Current password is incorrect")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.finish(w, s.st.SetUserPassword(r.Context(), u.ID, hash), "User not found")
}
```

- [ ] **Step 4: Write the admin page**

`internal/server/web/index.html`:

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RustDesk API Server</title>
  <link rel="stylesheet" href="/admin/style.css">
</head>
<body>
  <header>
    <h1>RustDesk API Server</h1>
    <div id="session" hidden>
      <span id="whoami"></span>
      <button id="logout" type="button">Log out</button>
    </div>
  </header>

  <p id="message" role="status" hidden></p>

  <main>
    <form id="login-view" hidden>
      <h2>Log in</h2>
      <label>User name <input id="login-name" autocomplete="username" required></label>
      <label>Password <input id="login-password" type="password" autocomplete="current-password" required></label>
      <button type="submit">Log in</button>
    </form>

    <div id="app-view" hidden>
      <section id="users-section" hidden>
        <h2>Users</h2>
        <div class="scroll"><table>
          <thead><tr><th>Name</th><th>Role</th><th>Status</th><th>Created</th><th>Actions</th></tr></thead>
          <tbody id="users"></tbody>
        </table></div>
        <form id="create-user" class="inline">
          <h3>Add user</h3>
          <label>User name <input id="new-name" autocomplete="off" required></label>
          <label>Password <input id="new-password" type="password" autocomplete="new-password" required minlength="8"></label>
          <label class="check"><input id="new-admin" type="checkbox"> Administrator</label>
          <button type="submit">Add user</button>
        </form>
      </section>

      <section id="devices-section" hidden>
        <h2>Devices</h2>
        <div class="scroll"><table>
          <thead><tr><th>ID</th><th>Host name</th><th>OS user</th><th>OS</th><th>Version</th><th>Account</th><th>Last seen</th><th>Actions</th></tr></thead>
          <tbody id="devices"></tbody>
        </table></div>
      </section>

      <section>
        <h2>Change my password</h2>
        <form id="self-password" class="inline">
          <label>Current password <input id="old-password" type="password" autocomplete="current-password" required></label>
          <label>New password <input id="new-self-password" type="password" autocomplete="new-password" required minlength="8"></label>
          <button type="submit">Change password</button>
        </form>
      </section>
    </div>
  </main>

  <script src="/admin/app.js"></script>
</body>
</html>
```

`internal/server/web/style.css`:

```css
:root {
  color-scheme: light dark;
  --border: #8884;
  --accent: #0b6bcb;
  --danger: #c0392b;
}
* { box-sizing: border-box; }
/* Display rules below (flex forms, tables) must not override the hidden attribute. */
[hidden] { display: none !important; }
body {
  margin: 0 auto;
  max-width: 72rem;
  padding: 1rem;
  font: 15px/1.5 system-ui, sans-serif;
}
header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  flex-wrap: wrap;
  border-bottom: 1px solid var(--border);
  padding-bottom: .5rem;
}
h1 { font-size: 1.25rem; margin: 0; }
h2 { font-size: 1.1rem; margin: 1.5rem 0 .5rem; }
h3 { font-size: 1rem; margin: 0; flex-basis: 100%; }
#message {
  margin: 1rem 0 0;
  padding: .5rem .75rem;
  border: 1px solid var(--accent);
  border-radius: 4px;
}
#message.error { border-color: var(--danger); color: var(--danger); }
.scroll { overflow-x: auto; }
table { border-collapse: collapse; width: 100%; }
th, td {
  text-align: left;
  padding: .35rem .6rem;
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}
td.wrap { white-space: normal; overflow-wrap: anywhere; min-width: 10rem; }
form { display: flex; flex-direction: column; gap: .6rem; max-width: 22rem; }
form.inline {
  flex-direction: row;
  flex-wrap: wrap;
  align-items: end;
  max-width: none;
  margin-top: 1rem;
}
label { display: flex; flex-direction: column; gap: .2rem; font-size: .9rem; }
label.check { flex-direction: row; align-items: center; gap: .4rem; }
input:not([type=checkbox]) {
  padding: .35rem .5rem;
  font: inherit;
  border: 1px solid var(--border);
  border-radius: 4px;
}
button {
  padding: .35rem .8rem;
  font: inherit;
  cursor: pointer;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  color: inherit;
}
button[type=submit] { background: var(--accent); border-color: var(--accent); color: #fff; }
td button { margin-right: .3rem; padding: .15rem .5rem; }
button.danger { color: var(--danger); border-color: var(--danger); }
```

`internal/server/web/app.js`:

```js
'use strict';

// Every value that comes from the server is rendered with textContent. Device details
// are reported by unauthenticated clients and must never be interpreted as markup.

const $ = (id) => document.getElementById(id);
let token = sessionStorage.getItem('token') || '';
let me = null;

async function api(method, path, body) {
  const headers = {};
  if (token) headers.Authorization = 'Bearer ' + token;
  const init = { method, headers };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  const resp = await fetch(path, init);
  const text = await resp.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch (e) {
      throw new Error('HTTP ' + resp.status);
    }
  }
  if (resp.status === 401 && path !== '/api/login') {
    setToken('');
    render();
  }
  if (data && data.error) throw new Error(data.error);
  if (!resp.ok) throw new Error('HTTP ' + resp.status);
  return data;
}

function setToken(value) {
  token = value;
  if (value) {
    sessionStorage.setItem('token', value);
  } else {
    sessionStorage.removeItem('token');
    me = null;
  }
}

function show(text, isError) {
  const box = $('message');
  box.textContent = text;
  box.className = isError ? 'error' : '';
  box.hidden = !text;
}

function cell(text, className) {
  const td = document.createElement('td');
  td.textContent = text;
  if (className) td.className = className;
  return td;
}

function button(label, onClick, className) {
  const b = document.createElement('button');
  b.type = 'button';
  b.textContent = label;
  if (className) b.className = className;
  b.addEventListener('click', onClick);
  return b;
}

function actions(...buttons) {
  const td = document.createElement('td');
  td.append(...buttons);
  return td;
}

function when(seconds) {
  return seconds ? new Date(seconds * 1000).toLocaleString() : '';
}

// run performs an action, reports the result, and reloads the tables.
async function run(action, done) {
  try {
    await action();
    show(done, false);
    await load();
  } catch (e) {
    show(e.message, true);
  }
}

function userRow(u) {
  const tr = document.createElement('tr');
  const self = u.name === me.name;
  const buttons = [
    button('Set password', () => {
      const password = prompt('New password for ' + u.name + ' (at least 8 characters):');
      if (password) run(() => api('PUT', '/api/admin/users/' + u.id + '/password', { password }), 'Password changed.');
    }),
  ];
  if (!self) {
    const next = u.status === 1 ? 0 : 1;
    buttons.push(button(next === 1 ? 'Enable' : 'Disable', () =>
      run(() => api('PUT', '/api/admin/users/' + u.id + '/status', { status: next }), next === 1 ? 'User enabled.' : 'User disabled.')));
    buttons.push(button('Delete', () => {
      if (confirm('Delete user ' + u.name + ' and their address book?')) {
        run(() => api('DELETE', '/api/admin/users/' + u.id), 'User deleted.');
      }
    }, 'danger'));
  }
  tr.append(
    cell(u.name),
    cell(u.is_admin ? 'Administrator' : 'User'),
    cell(u.status === 1 ? 'Active' : 'Disabled'),
    cell(when(u.created_at)),
    actions(...buttons),
  );
  return tr;
}

function deviceRow(d) {
  const tr = document.createElement('tr');
  const buttons = [];
  if (d.user) {
    buttons.push(button('Unbind', () =>
      run(() => api('POST', '/api/admin/devices/' + encodeURIComponent(d.id) + '/unbind'), 'Device unbound.')));
  }
  buttons.push(button('Delete', () => {
    if (confirm('Delete device ' + d.id + '?')) {
      run(() => api('DELETE', '/api/admin/devices/' + encodeURIComponent(d.id)), 'Device deleted.');
    }
  }, 'danger'));
  tr.append(
    cell(d.id),
    cell(d.hostname, 'wrap'),
    cell(d.username, 'wrap'),
    cell(d.os, 'wrap'),
    cell(d.version),
    cell(d.user || '(none)'),
    cell(when(d.last_online_at)),
    actions(...buttons),
  );
  return tr;
}

async function load() {
  if (!me.is_admin) return;
  const [users, devices] = await Promise.all([api('GET', '/api/admin/users'), api('GET', '/api/admin/devices')]);
  $('users').replaceChildren(...users.map(userRow));
  $('devices').replaceChildren(...devices.map(deviceRow));
}

async function render() {
  if (token && !me) {
    try {
      me = await api('POST', '/api/currentUser', {});
    } catch (e) {
      setToken('');
    }
  }
  const loggedIn = Boolean(token && me);
  $('login-view').hidden = loggedIn;
  $('app-view').hidden = !loggedIn;
  $('session').hidden = !loggedIn;
  if (!loggedIn) return;
  $('whoami').textContent = me.name;
  $('users-section').hidden = !me.is_admin;
  $('devices-section').hidden = !me.is_admin;
  try {
    await load();
  } catch (e) {
    show(e.message, true);
  }
}

$('login-view').addEventListener('submit', async (event) => {
  event.preventDefault();
  try {
    const result = await api('POST', '/api/login', {
      username: $('login-name').value,
      password: $('login-password').value,
      type: 'account',
    });
    setToken(result.access_token);
    me = result.user;
    $('login-password').value = '';
    show('', false);
    await render();
  } catch (e) {
    show(e.message, true);
  }
});

$('logout').addEventListener('click', async () => {
  try {
    await api('POST', '/api/logout', {});
  } catch (e) {
    // The session is discarded locally either way.
  }
  setToken('');
  show('', false);
  render();
});

$('create-user').addEventListener('submit', (event) => {
  event.preventDefault();
  const form = event.target;
  run(async () => {
    await api('POST', '/api/admin/users', {
      name: $('new-name').value,
      password: $('new-password').value,
      is_admin: $('new-admin').checked,
    });
    form.reset();
  }, 'User added.');
});

$('self-password').addEventListener('submit', async (event) => {
  event.preventDefault();
  try {
    await api('PUT', '/api/self/password', {
      old_password: $('old-password').value,
      new_password: $('new-self-password').value,
    });
    event.target.reset();
    setToken('');
    await render();
    show('Password changed. Log in again with the new password.', false);
  } catch (e) {
    show(e.message, true);
  }
});

render();
```

- [ ] **Step 5: Run the tests to verify they pass**

Run: `scripts/go test ./internal/server/`
Expected: `ok`

- [ ] **Step 6: Commit**

```bash
git add internal/server
git commit -m "Add admin API, self-service password change, and admin page"
```

---

### Task 8: Configuration, initial admin, and the binary

**Files:**
- Create: `internal/config/config.go`, `internal/server/bootstrap.go`, `cmd/rustdesk-api-server/main.go`, `VERSION`
- Test: `internal/config/config_test.go`, `internal/server/bootstrap_test.go`

**Interfaces:**
- Consumes: `server.New`, `server.Options`, `store.Open`, `validUserName`, `auth.ValidatePassword`, `auth.HashPassword`.
- Produces:
  - `config.Config{ Listen, DataDir, AdminUsername, AdminPassword string; MaxPeersPerAB int }`
  - `config.Load(getenv func(string) string) (Config, error)`
  - `server.Bootstrap(ctx context.Context, st *store.Store, name, password string, log *slog.Logger) error`

- [ ] **Step 1: Write the failing tests**

`internal/config/config_test.go`:

```go
package config

import "testing"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Listen: ":21114", DataDir: "/data", AdminUsername: "admin"}
	if c != want {
		t.Fatalf("defaults = %+v, want %+v", c, want)
	}
}

func TestOverrides(t *testing.T) {
	c, err := Load(env(map[string]string{
		"RDAPI_LISTEN": "127.0.0.1:8080", "RDAPI_DATA_DIR": "/var/lib/rdapi",
		"RDAPI_ADMIN_USERNAME": "root", "RDAPI_ADMIN_PASSWORD": "s3cretpass", "RDAPI_MAX_PEERS_PER_AB": "500",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Listen: "127.0.0.1:8080", DataDir: "/var/lib/rdapi", AdminUsername: "root", AdminPassword: "s3cretpass", MaxPeersPerAB: 500}
	if c != want {
		t.Fatalf("config = %+v, want %+v", c, want)
	}
}

func TestInvalidValues(t *testing.T) {
	for _, bad := range []map[string]string{
		{"RDAPI_MAX_PEERS_PER_AB": "many"},
		{"RDAPI_MAX_PEERS_PER_AB": "-1"},
		{"RDAPI_LISTEN": "no-port"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("Load(%v) succeeded, want an error", bad)
		}
	}
}
```

`internal/server/bootstrap_test.go`:

```go
package server

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
)

func TestBootstrapWithPassword(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if err := Bootstrap(context.Background(), e.st, "root", "chosenpass1", log); err != nil {
		t.Fatal(err)
	}
	u, err := e.st.UserByName(context.Background(), "root")
	if err != nil || !u.IsAdmin || !auth.CheckPassword(u.PasswordHash, "chosenpass1") {
		t.Fatalf("admin not created correctly: %+v, %v", u, err)
	}
	if strings.Contains(logs.String(), "chosenpass1") {
		t.Fatal("a configured password must never be logged")
	}

	// A second start must not create another user or touch the existing one.
	if err := Bootstrap(context.Background(), e.st, "other", "otherpass12", log); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.st.CountUsers(context.Background()); n != 1 {
		t.Fatalf("%d users after second bootstrap, want 1", n)
	}
}

func TestBootstrapGeneratesPassword(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	if err := Bootstrap(context.Background(), e.st, "admin", "", slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(logs.String(), "password=")
	if !found {
		t.Fatalf("generated password was not logged: %s", logs.String())
	}
	password := strings.Fields(after)[0]
	if len(password) < 16 {
		t.Fatalf("generated password %q is too short", password)
	}
	e.login("admin", password)
}

func TestBootstrapRejectsBadInput(t *testing.T) {
	e := newEnv(t)
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	if err := Bootstrap(context.Background(), e.st, "bad name", "chosenpass1", log); err == nil {
		t.Error("invalid user name accepted")
	}
	if err := Bootstrap(context.Background(), e.st, "admin", "short", log); err == nil {
		t.Error("short password accepted")
	}
	if n, _ := e.st.CountUsers(context.Background()); n != 0 {
		t.Fatalf("%d users created from invalid input", n)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `scripts/go test ./internal/config/ ./internal/server/`
Expected: FAIL to compile with `undefined: Load` and `undefined: Bootstrap`.

- [ ] **Step 3: Implement configuration**

`internal/config/config.go`:

```go
// Package config reads the server's settings from environment variables.
package config

import (
	"fmt"
	"net"
	"strconv"
)

// Config is the server's runtime configuration.
type Config struct {
	Listen        string
	DataDir       string
	AdminUsername string
	AdminPassword string
	MaxPeersPerAB int
}

// Load reads RDAPI_* variables through getenv, applying defaults.
func Load(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := Config{
		Listen:        get("RDAPI_LISTEN", ":21114"),
		DataDir:       get("RDAPI_DATA_DIR", "/data"),
		AdminUsername: get("RDAPI_ADMIN_USERNAME", "admin"),
		AdminPassword: getenv("RDAPI_ADMIN_PASSWORD"),
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return Config{}, fmt.Errorf("RDAPI_LISTEN %q is not host:port: %w", c.Listen, err)
	}
	n, err := strconv.Atoi(get("RDAPI_MAX_PEERS_PER_AB", "0"))
	if err != nil || n < 0 {
		return Config{}, fmt.Errorf("RDAPI_MAX_PEERS_PER_AB must be a non-negative integer")
	}
	c.MaxPeersPerAB = n
	return c, nil
}
```

- [ ] **Step 4: Implement the initial admin**

`internal/server/bootstrap.go`:

```go
package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// Bootstrap creates the first administrator when the database has no users.
// With an empty password it generates one and logs it once.
func Bootstrap(ctx context.Context, st *store.Store, name, password string, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if !validUserName(name) {
		return fmt.Errorf("initial admin user name %q is invalid: use 1 to 64 letters, digits, and . _ @ -", name)
	}
	generated := password == ""
	if generated {
		var b [15]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		password = base64.RawURLEncoding.EncodeToString(b[:])
	}
	if err := auth.ValidatePassword(password); err != nil {
		return fmt.Errorf("initial admin password: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(ctx, name, hash, true); err != nil {
		return err
	}
	if generated {
		log.Warn("created the initial administrator with a generated password; change it after logging in",
			"username", name, "password", password)
	} else {
		log.Info("created the initial administrator", "username", name)
	}
	return nil
}
```

- [ ] **Step 5: Implement the binary**

`VERSION`:

```
0.1.0
```

`cmd/rustdesk-api-server/main.go`:

```go
// Command rustdesk-api-server serves the RustDesk client API over plain HTTP.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/SecretNest/RustDesk-API-Server/internal/config"
	"github.com/SecretNest/RustDesk-API-Server/internal/server"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		log.Error("invalid configuration", "err", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(cfg.Listen))
	}
	if err := run(cfg, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config, log *slog.Logger) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "rustdesk-api-server.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := server.Bootstrap(ctx, st, cfg.AdminUsername, cfg.AdminPassword, log); err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.New(server.Options{Store: st, MaxPeersPerAB: cfg.MaxPeersPerAB, Logger: log}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Listen, "version", version)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// healthcheck asks the local server for a cheap endpoint; the exit code is the result.
// The runtime image has no shell or curl, so the binary checks itself.
func healthcheck(listen string) int {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/api/login-options")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
```

- [ ] **Step 6: Run everything**

Run: `scripts/go vet ./... && scripts/go test ./... && scripts/go build -o /dev/null ./cmd/rustdesk-api-server`
Expected: no vet output, every package `ok`, build succeeds.

Run: `scripts/go fmt ./...`
Expected: no output. Any file it prints was just reformatted; rerun the tests and include it in the commit.

- [ ] **Step 7: Commit**

```bash
git add internal/config internal/server cmd VERSION
git commit -m "Add configuration, initial admin bootstrap, and the server binary"
```

---

### Task 9: Docker image, workflows, and README

**Files:**
- Create: `Dockerfile`, `.dockerignore`, `.github/workflows/ci.yml`, `.github/workflows/docker-publish.yml`, `README.md`

**Interfaces:**
- Consumes: the binary from Task 8 (`main.version`, `healthcheck` subcommand, `RDAPI_*` variables).
- Produces: image target `runtime`; workflow `Build and publish Docker image` (manual dispatch).

- [ ] **Step 1: Write the Dockerfile**

`.dockerignore`:

```
.git
.github
docs
data
*.db
*.db-shm
*.db-wal
README.md
```

`Dockerfile`:

```dockerfile
# syntax=docker/dockerfile:1

# The build stage always runs on the builder's own architecture and cross-compiles,
# so multi-platform builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/rustdesk-api-server ./cmd/rustdesk-api-server
RUN mkdir /out/data

FROM gcr.io/distroless/static:nonroot AS runtime
COPY --from=build /out/rustdesk-api-server /usr/local/bin/rustdesk-api-server
# Pre-created and owned by the runtime user so that a fresh named volume is writable.
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME /data
EXPOSE 21114
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/usr/local/bin/rustdesk-api-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/rustdesk-api-server"]
```

- [ ] **Step 2: Build the image and smoke-test it**

```bash
docker build --target runtime --build-arg VERSION=0.1.0 -t rustdesk-api-server:dev .
docker rm -f rdapi-smoke 2>/dev/null; docker volume rm rdapi-smoke 2>/dev/null
docker run -d --name rdapi-smoke -p 127.0.0.1:21114:21114 -v rdapi-smoke:/data \
  -e RDAPI_ADMIN_PASSWORD=smoke-test-pass rustdesk-api-server:dev
sleep 2
curl -sS -i http://127.0.0.1:21114/api/login-options
curl -sS -i http://127.0.0.1:21114/api/does-not-exist
curl -sS -X POST http://127.0.0.1:21114/api/login -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"smoke-test-pass","type":"account"}'
docker logs rdapi-smoke
```

Expected:
- `login-options`: `HTTP/1.1 200 OK`, `Content-Type: application/json`, body `[]`.
- `does-not-exist`: `HTTP/1.1 404 Not Found`, body `{"error":"Not found"}`.
- `login`: JSON containing `"type":"access_token"` and `"is_admin":true`.
- Logs: `created the initial administrator` and `listening addr=:21114 version=0.1.0`; the password does not appear.

Then check persistence, the health check, and the non-root user:

```bash
docker restart rdapi-smoke && sleep 8
docker inspect -f '{{.State.Health.Status}} user={{.Config.User}}' rdapi-smoke
curl -sS -X POST http://127.0.0.1:21114/api/login -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"smoke-test-pass","type":"account"}'
docker rm -f rdapi-smoke && docker volume rm rdapi-smoke
```

Expected: `healthy user=nonroot` (or `65532`), and the login still succeeds after the restart.

- [ ] **Step 3: Write the CI workflow**

`.github/workflows/ci.yml`:

```yaml
name: CI

on:
  push:
    branches: [main]
  pull_request:
  workflow_dispatch:  # run on a feature branch before merging

permissions:
  contents: read

concurrency:
  group: ci-${{ github.ref }}
  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}

jobs:
  test:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - name: Format
        run: test -z "$(gofmt -l .)" || { gofmt -l .; echo "::error::Run gofmt on the files above."; exit 1; }
      - name: Vet
        run: go vet ./...
      - name: Test
        run: go test -race ./...

  image:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    steps:
      - uses: actions/checkout@v4
      - uses: docker/setup-buildx-action@v3
      - name: Build (amd64 + arm64, no push)
        uses: docker/build-push-action@v6
        with:
          context: .
          target: runtime
          platforms: linux/amd64,linux/arm64
          push: false
```

- [ ] **Step 4: Write the publish workflow**

`.github/workflows/docker-publish.yml`:

```yaml
name: Build and publish Docker image

# Manual trigger only. The version comes from the VERSION file unless typed into the form.
on:
  workflow_dispatch:
    inputs:
      version:
        description: "Version tag to publish. Leave empty to use the VERSION file."
        required: false
      move_latest:
        description: "Also move the `latest` tag to this build. Leave off when republishing an older version."
        type: boolean
        default: true

# Two dispatches must not race on the `latest` and `buildcache` tags.
concurrency:
  group: docker-publish
  cancel-in-progress: false

env:
  IMAGE: ghcr.io/secretnest/rustdesk-api-server
  # ACR_REGISTRY is the Alibaba Cloud registry host (org secret); the repository path is fixed.
  ACR_IMAGE: ${{ secrets.ACR_REGISTRY }}/secretnest/rustdesk-api-server

jobs:
  build-and-push:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    permissions:
      contents: read
      packages: write
    steps:
      - uses: actions/checkout@v4

      - uses: docker/setup-buildx-action@v3

      - name: Log in to GHCR
        uses: docker/login-action@v3
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}

      - name: Log in to ACR
        uses: docker/login-action@v3
        with:
          registry: ${{ secrets.ACR_REGISTRY }}
          username: ${{ secrets.ACR_USERNAME }}
          password: ${{ secrets.ACR_PASSWORD }}

      - name: Resolve version
        id: version
        env:
          INPUT_VERSION: ${{ inputs.version }}
        run: |
          set -euo pipefail
          declared="$(tr -d '[:space:]' < VERSION)"
          v="${INPUT_VERSION:-$declared}"
          case "$v" in
            '') echo "::error::The VERSION file is empty and no version was supplied."; exit 1 ;;
            *[!0-9.]*|.*|*.) echo "::error::Version '$v' is not a dotted numeric version."; exit 1 ;;
          esac
          echo "version=$v" >> "$GITHUB_OUTPUT"

      - name: Compute tags
        id: meta
        uses: docker/metadata-action@v5
        with:
          images: |
            ${{ env.IMAGE }}
            ${{ env.ACR_IMAGE }}
          tags: |
            type=raw,value=${{ steps.version.outputs.version }}
            type=raw,value=latest,enable=${{ inputs.move_latest }}

      - name: Build and push (amd64 + arm64)
        uses: docker/build-push-action@v6
        with:
          context: .
          target: runtime
          platforms: linux/amd64,linux/arm64
          push: true
          build-args: |
            VERSION=${{ steps.version.outputs.version }}
          tags: ${{ steps.meta.outputs.tags }}
          labels: ${{ steps.meta.outputs.labels }}
          # Attestation manifests are rejected by ACR ("unknown manifest class"), so both stay off.
          provenance: false
          sbom: false
          cache-from: type=registry,ref=${{ env.IMAGE }}:buildcache
          cache-to: type=registry,ref=${{ env.IMAGE }}:buildcache,mode=max,image-manifest=true,oci-mediatypes=true,ignore-error=true
```

QEMU is not set up on purpose: the Dockerfile cross-compiles in a native build stage and the runtime stage only copies files.

- [ ] **Step 5: Write the README**

`README.md`:

````markdown
# RustDesk API Server

An unofficial, open-source API server for self-hosted [RustDesk](https://github.com/rustdesk/rustdesk). It lets the stock RustDesk client log in to an account, sync a personal address book, and list all of your own devices — features that otherwise need RustDesk Server Pro.

> This project is not affiliated with, endorsed by, or supported by RustDesk or Purslane Ltd. "RustDesk" is their trademark and is used here only to describe compatibility. If you need the full feature set or commercial support, buy [RustDesk Server Pro](https://rustdesk.com/pricing).

## What it does

- **Account login** with a user name and password.
- **Personal address book**: devices, tags, aliases, and notes, synced across every client you log in to.
- **My devices**: every device logged in to your account appears in the client's device list, ready to connect.
- **Multiple users**, each with a private address book and device list.
- **A small admin page** for managing users and devices.
- One Docker image (amd64 and arm64), one SQLite file, no other services.

Not included: OIDC / single sign-on, two-factor login, shared address books, device groups, strategies, audit logs, session recording uploads, and a web client. The client's calls for those features get a harmless empty answer.

Written against the API calls made by RustDesk client 1.5.5. Other versions may call endpoints this server does not know; please open an issue if one misbehaves.

## Quick start

You need a working self-hosted RustDesk server (`hbbs` and `hbbr`) first. This project adds the API server next to it.

```bash
docker run -d --name rustdesk-api-server \
  --restart unless-stopped \
  -p 21114:21114 \
  -v rustdesk-api-data:/data \
  -e RDAPI_ADMIN_PASSWORD='choose-a-long-password' \
  ghcr.io/secretnest/rustdesk-api-server:latest
```

Or with Docker Compose:

```yaml
services:
  rustdesk-api-server:
    image: ghcr.io/secretnest/rustdesk-api-server:latest
    restart: unless-stopped
    ports:
      - "21114:21114"
    volumes:
      - rustdesk-api-data:/data
    environment:
      RDAPI_ADMIN_PASSWORD: choose-a-long-password

volumes:
  rustdesk-api-data:
```

Then:

1. Open `http://<server>:21114/admin` and log in as `admin` with the password you set. If you did not set one, a random password is printed once in the container log (`docker logs rustdesk-api-server`); change it right after logging in, because logs are often kept and forwarded. Setting `RDAPI_ADMIN_PASSWORD` avoids putting a password in the log at all.
2. Add a user for each person.
3. In the RustDesk client, open **Settings → Network → ID/Relay server** and set **API server** to this server's address (see below), then log in from **Settings → Account**.

The image is also published to Alibaba Cloud Container Registry for users in mainland China.

## Pointing the client at the server

- If the API server runs on the same host as `hbbs` and listens on port 21114, you can leave the client's **API server** field empty: the client defaults to `http://<ID server>:21114`.
- Otherwise enter the full address, for example `https://rustdesk-api.example.com`.
- The client removes `:21114` from an `https://` address. Behind an HTTPS reverse proxy, serve the API on port 443.

## HTTPS

**This server speaks plain HTTP only.** Passwords and access tokens cross the network in clear text unless you put it behind something that terminates TLS. Do that whenever the server is reachable from outside a network you fully trust.

nginx:

```nginx
server {
    listen 443 ssl;
    server_name rustdesk-api.example.com;

    ssl_certificate     /etc/ssl/rustdesk-api.example.com/fullchain.pem;
    ssl_certificate_key /etc/ssl/rustdesk-api.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:21114;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

When a reverse proxy runs on the same host, publish the container port on the loopback interface only: `-p 127.0.0.1:21114:21114`.

Cloudflare Tunnel: add a public hostname to your tunnel with the service set to `http://localhost:21114` (or `http://rustdesk-api-server:21114` when `cloudflared` shares a Docker network with the container).

## Configuration

| Environment variable | Default | Description |
|---|---|---|
| `RDAPI_LISTEN` | `:21114` | Address to listen on. |
| `RDAPI_DATA_DIR` | `/data` | Directory that holds the SQLite database. |
| `RDAPI_ADMIN_USERNAME` | `admin` | Name of the first administrator. Used only when the database has no users. |
| `RDAPI_ADMIN_PASSWORD` | random | Password of the first administrator, 8 to 72 bytes. Used only when the database has no users. |
| `RDAPI_MAX_PEERS_PER_AB` | `0` | Maximum number of devices in one address book. `0` means unlimited. |

## Data and backups

Everything is stored in `/data/rustdesk-api-server.db`. To back up, stop the container first and then copy the volume. Copying the files while the server is running can produce a backup that does not open.

The container runs as a non-root user (UID 65532). A named volume works out of the box. If you bind-mount a host directory instead, make it writable by that user: `chown 65532:65532 /path/on/host`.

## Administration

The admin page at `/admin` lets administrators add users, set passwords, disable or delete users, and see, unbind, or delete devices. Every user can log in there to change their own password. Changing a password or disabling a user signs them out everywhere.

## How devices are listed

Every RustDesk client that has this server as its API server reports its ID and basic system details, without logging in. A device is attached to an account when someone logs in to that account on it, and from then on it appears in that account's device list. Devices nobody has logged in on are visible only to administrators.

A device record follows the installation that registered its ID. If a machine keeps its RustDesk ID across an operating system reinstall, log in to the same account on it again and the record follows the new installation. If the ID is attached to a different account, an administrator has to unbind or delete the device on the admin page first.

## Security notes

- Use HTTPS in front of the server (see above).
- The lock is per user name, so anyone who can reach the server can keep a known name locked out by failing logins on purpose. Give the first administrator a name that is not `admin` (`RDAPI_ADMIN_USERNAME`) if the server is reachable by people you do not trust.
- Five failed logins in a row lock a user name for five minutes. Wrong guesses at the current password on the change-password form count toward the same limit.
- Access tokens do not expire on their own. They are revoked on logout, on password change, and when the user is disabled or deleted.
- Device registration is unauthenticated by design of the RustDesk protocol. Anyone who can reach the server can create device records, including for an ID that is not theirs, but cannot attach one to an account without that account's password. Logging in on the real device reclaims its ID from such a record. Device IDs are limited to 32 letters, digits, `_`, and `-`, and reported details are cut to 256 bytes each; the number of records is not limited. Unclaimed records are visible only to administrators, who can delete them.

## Building from source

Docker is the only requirement; `scripts/go` runs the Go toolchain in a container.

```bash
scripts/go test ./...
docker build --target runtime -t rustdesk-api-server:dev .
```

## License

[MIT](LICENSE). This is an independent implementation written against the behavior of the open-source RustDesk client; it contains no RustDesk code.
````

- [ ] **Step 6: Validate the workflows and the README claims**

```bash
docker run --rm -v "$PWD:/repo" -w /repo rhysd/actionlint:latest -color
```

Expected: no output (no findings).

Re-read the README against the code: every environment variable, default, path (`/admin`, `/data/rustdesk-api-server.db`), UID, and behavior stated there must match what Tasks 1 to 8 built.

- [ ] **Step 7: Commit**

```bash
git add Dockerfile .dockerignore .github README.md
git commit -m "Add Docker image, CI and publish workflows, and README"
```

---

### Task 10: Publish

This task changes things outside the working tree. Do each step only after the human partner confirms it.

- [ ] **Step 1: Push the branch and let CI run**

```bash
git push -u origin initial-implementation
gh pr create --fill --base main
gh pr checks --watch
```

Expected: both `test` and `image` jobs pass.

- [ ] **Step 2: Merge**

```bash
gh pr merge --squash --delete-branch
git switch main && git pull
```

- [ ] **Step 3: Publish the image**

```bash
gh workflow run docker-publish.yml --ref main
gh run watch "$(gh run list --workflow docker-publish.yml --limit 1 --json databaseId -q '.[0].databaseId')"
```

Expected: the run succeeds and pushes `0.1.0` and `latest` to both registries. If the ACR login step fails, the org secrets `ACR_REGISTRY`, `ACR_USERNAME`, and `ACR_PASSWORD` are not visible to this repository; the org owner must grant access.

- [ ] **Step 4: Make the GHCR package public and verify the pull**

The org owner sets the package's visibility to public in GitHub (Packages → rustdesk-api-server → Package settings). Then, from a session that is not logged in to GHCR:

```bash
docker logout ghcr.io
docker pull ghcr.io/secretnest/rustdesk-api-server:0.1.0
docker run --rm ghcr.io/secretnest/rustdesk-api-server:0.1.0 healthcheck; echo "exit=$?"
```

Expected: the pull succeeds anonymously; `exit=1` (no server is running inside that throwaway container, which proves the binary starts).

- [ ] **Step 5: Manual acceptance with a real client**

With RustDesk 1.5.5 pointed at the running server, the human partner confirms: login succeeds with no error dialog; a peer added to the address book on one client appears on a second client; tags, alias, and note edits sync; the device list tab shows both logged-in devices; logout works.
