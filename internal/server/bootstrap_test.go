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
