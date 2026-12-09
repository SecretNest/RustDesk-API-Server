package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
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

func TestLoginReplacesTheSameDevicesToken(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)
	insert := func(hash string, uid int64, id, uuid string) {
		t.Helper()
		if err := s.InsertToken(ctx, hash, uid, id, uuid); err != nil {
			t.Fatal(err)
		}
	}
	alive := func(hash string) bool {
		_, err := s.UserByTokenHash(ctx, hash)
		return err == nil
	}
	insert("old", a.ID, "100", "u100")
	insert("other-device", a.ID, "200", "u200")
	insert("bob-same-device", b.ID, "100", "u100")
	insert("browser-1", a.ID, "", "")
	insert("browser-2", a.ID, "", "")
	insert("new", a.ID, "100", "u100")

	if alive("old") {
		t.Error("a second login from the same device left the first token valid")
	}
	for _, hash := range []string{"new", "other-device", "bob-same-device", "browser-1", "browser-2"} {
		if !alive(hash) {
			t.Errorf("token %q was revoked by an unrelated login", hash)
		}
	}
}

func TestIdleTokensExpire(t *testing.T) {
	s := newStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.clock = func() time.Time { return now }
	a := mustUser(t, s, "alice", false)
	for _, hash := range []string{"idle", "used"} {
		if err := s.InsertToken(ctx, hash, a.ID, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(100 * 24 * time.Hour)
	if _, err := s.UserByTokenHash(ctx, "used"); err != nil {
		t.Fatalf("token rejected after 100 days: %v", err)
	}
	now = now.Add(100 * 24 * time.Hour) // "idle" unused for 200 days, "used" for 100
	if _, err := s.UserByTokenHash(ctx, "idle"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token unused for 200 days: err = %v, want ErrNotFound", err)
	}
	if _, err := s.UserByTokenHash(ctx, "used"); err != nil {
		t.Fatalf("token used 100 days ago was rejected: %v", err)
	}
	// Expired rows are removed, not just ignored.
	if err := s.InsertToken(ctx, "fresh", a.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tokens`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d token rows remain, want 2 (used, fresh): %v", n, err)
	}
}

// A database created by version 0.1.0 must open and keep its data.
func TestUpgradeFromFirstSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	all := migrations
	migrations = all[:1]
	s, err := Open(path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO devices (id, uuid, hostname, last_online_at, created_at) VALUES ('100', 'u', 'pc', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer s.Close()
	devs, err := s.ListDevices(ctx)
	if err != nil || len(devs) != 1 || devs[0].Hostname != "pc" || devs[0].RefusedUser != "" || devs[0].RefusedAt != 0 {
		t.Fatalf("after upgrade: %+v, %v", devs, err)
	}
}
