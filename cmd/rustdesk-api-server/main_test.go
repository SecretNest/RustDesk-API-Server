package main

import (
	"os"
	"strings"
	"testing"
)

func TestHealthURL(t *testing.T) {
	cases := map[string]string{
		":21114":            "http://127.0.0.1:21114/api/login-options",
		"0.0.0.0:8080":      "http://127.0.0.1:8080/api/login-options",
		"[::]:8080":         "http://[::1]:8080/api/login-options",
		"127.0.0.1:9000":    "http://127.0.0.1:9000/api/login-options",
		"192.168.1.5:21114": "http://192.168.1.5:21114/api/login-options",
		"[fd00::5]:21114":   "http://[fd00::5]:21114/api/login-options",
	}
	for listen, want := range cases {
		got, err := healthURL(listen)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", listen, got, err, want)
		}
	}
	if _, err := healthURL("no-port"); err == nil {
		t.Error("healthURL accepted an address without a port")
	}
}

func TestRunAs(t *testing.T) {
	cases := []struct {
		name              string
		dirUID, dirGID    int
		wantUID, wantGID  int
		wantTakeOwnership bool
	}{
		// A fresh named volume, or one created by an earlier version: already ours.
		{"image default owner", 65532, 65532, 65532, 65532, false},
		// A host directory the user created: run as that user, leave its ownership alone.
		{"host user's directory", 1000, 1000, 1000, 1000, false},
		{"host user, other group", 1001, 100, 1001, 100, false},
		// A directory owned by root (Docker creates missing bind-mount sources that way):
		// never keep running as root; take the directory for the unprivileged user.
		{"root-owned directory", 0, 0, 65532, 65532, true},
		{"root user, other group", 0, 1000, 65532, 65532, true},
	}
	for _, c := range cases {
		uid, gid, take := runAs(c.dirUID, c.dirGID)
		if uid != c.wantUID || gid != c.wantGID || take != c.wantTakeOwnership {
			t.Errorf("%s: runAs(%d, %d) = %d, %d, %v; want %d, %d, %v",
				c.name, c.dirUID, c.dirGID, uid, gid, take, c.wantUID, c.wantGID, c.wantTakeOwnership)
		}
		if uid == 0 {
			t.Errorf("%s: the server would keep running as root", c.name)
		}
	}
}

func TestCheckWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	dir := t.TempDir()
	if err := checkWritable(dir); err != nil {
		t.Fatalf("writable directory reported as unusable: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the check left %d files behind", len(entries))
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := checkWritable(dir)
	if err == nil {
		t.Fatal("read-only directory reported as writable")
	}
	// The message has to tell the user what to do, not just that SQLite failed.
	for _, want := range []string{dir, "not writable", "chown", "--user"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}
