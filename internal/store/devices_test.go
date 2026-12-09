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
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "real", Hostname: "pc", InfoJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "fake", Hostname: "evil", InfoJSON: "{}"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("sysinfo with wrong uuid: err = %v, want ErrConflict", err)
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

// Sysinfo is unauthenticated, so anyone can register an ID first. A login proves more
// than a sysinfo upload does, so it must be able to reclaim an ID nobody owns.
func TestLoginReclaimsSquattedID(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "squatter", Hostname: "evil", Username: "mallory", OS: "x", CPU: "c", Memory: "m", Version: "v", InfoJSON: `{"a":1}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "100", "real", a.ID, "alice-pc", "linux"); err != nil {
		t.Fatalf("login from the real device could not reclaim its ID: %v", err)
	}
	devs, total, err := s.ListUserDevices(ctx, a.ID, 0, 10)
	if err != nil || total != 1 {
		t.Fatalf("ListUserDevices = %+v, %d, %v", devs, total, err)
	}
	d := devs[0]
	if d.UUID != "real" || d.Hostname != "alice-pc" || d.OS != "linux" || d.Username != "" || d.CPU != "" || d.Memory != "" || d.Version != "" {
		t.Fatalf("the squatter's details survived the takeover: %+v", d)
	}
	// From now on the real device reports, and the squatter is the one rejected.
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "real", Hostname: "alice-pc", InfoJSON: "{}"}); err != nil {
		t.Fatalf("real device sysinfo after takeover: %v", err)
	}
	if err := s.UpsertSysinfo(ctx, Sysinfo{ID: "100", UUID: "squatter", Hostname: "evil", InfoJSON: "{}"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("squatter sysinfo after takeover: err = %v, want ErrConflict", err)
	}
}

// The same user logging in again after a reinstall (new uuid, same ID) keeps the device.
func TestOwnerReclaimsAfterReinstall(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	if err := s.BindDevice(ctx, "100", "old", a.ID, "pc", "linux"); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "100", "new", a.ID, "pc2", "linux"); err != nil {
		t.Fatalf("owner could not rebind after reinstall: %v", err)
	}
	devs, _, _ := s.ListUserDevices(ctx, a.ID, 0, 10)
	if len(devs) != 1 || devs[0].UUID != "new" || devs[0].Hostname != "pc2" {
		t.Fatalf("devices = %+v", devs)
	}
}

// A device that belongs to one user cannot be taken by another user who merely claims its ID.
func TestBoundDeviceCannotBeTakenByAnotherUser(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)
	if err := s.BindDevice(ctx, "100", "real", a.ID, "alice-pc", "linux"); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "100", "fake", b.ID, "evil", "linux"); !errors.Is(err, ErrConflict) {
		t.Fatalf("bind by another user with a different uuid: err = %v, want ErrConflict", err)
	}
	devs, total, _ := s.ListUserDevices(ctx, a.ID, 0, 10)
	if total != 1 || devs[0].UUID != "real" || devs[0].Hostname != "alice-pc" {
		t.Fatalf("alice's device was modified: %+v", devs)
	}
	if _, total, _ := s.ListUserDevices(ctx, b.ID, 0, 10); total != 0 {
		t.Fatalf("bob gained %d devices", total)
	}
}

// When a login cannot claim a device because another account owns its ID, the user gets
// no message. The refusal is recorded on the device so an administrator can see it.
func TestRefusedBindIsRecorded(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)
	if err := s.BindDevice(ctx, "100", "real", a.ID, "pc", "linux"); err != nil {
		t.Fatal(err)
	}
	if err := s.BindDevice(ctx, "100", "other", b.ID, "x", "linux"); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	devs, _ := s.ListDevices(ctx)
	if devs[0].RefusedUser != "bob" || devs[0].RefusedAt == 0 {
		t.Fatalf("refusal not recorded: %+v", devs[0])
	}
	if devs[0].UserName != "alice" || devs[0].UUID != "real" {
		t.Fatalf("the device itself changed: %+v", devs[0])
	}
	// Unbinding is how an administrator resolves it, so it clears the notice.
	if err := s.UnbindDevice(ctx, "100"); err != nil {
		t.Fatal(err)
	}
	devs, _ = s.ListDevices(ctx)
	if devs[0].RefusedUser != "" || devs[0].RefusedAt != 0 {
		t.Fatalf("notice survived unbind: %+v", devs[0])
	}
}

func TestUnbindUserDevice(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)
	if err := s.BindDevice(ctx, "100", "u", a.ID, "pc", "linux"); err != nil {
		t.Fatal(err)
	}
	if err := s.UnbindUserDevice(ctx, b.ID, "100"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unbind by a non-owner: err = %v, want ErrNotFound", err)
	}
	if _, total, _ := s.ListUserDevices(ctx, a.ID, 0, 10); total != 1 {
		t.Fatal("a non-owner unbound the device")
	}
	if err := s.UnbindUserDevice(ctx, a.ID, "100"); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := s.ListUserDevices(ctx, a.ID, 0, 10); total != 0 {
		t.Fatal("device still bound")
	}
	if all, _ := s.ListDevices(ctx); len(all) != 1 || all[0].UserID != nil {
		t.Fatalf("the device record must remain, unbound: %+v", all)
	}
}
