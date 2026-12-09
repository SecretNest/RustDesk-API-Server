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
