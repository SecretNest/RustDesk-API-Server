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

// Failed logins for names that are not accounts must be answered exactly like those for
// real accounts (so names cannot be enumerated), but must be counted apart from them:
// invented names are unlimited, and must never crowd real accounts out of the throttle.
func TestUnknownNamesAreThrottledApartFromAccounts(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	for i := 0; i < 5; i++ {
		resp, body := e.do("POST", "/api/login", "", map[string]any{"username": "ghost", "password": "wrong-password"})
		wantError(t, resp, body, 401)
	}
	resp, body := e.do("POST", "/api/login", "", map[string]any{"username": "ghost", "password": "wrong-password"})
	wantError(t, resp, body, 429)
	if e.s.throttle.Locked("ghost") {
		t.Fatal("a name that is not an account occupies the account throttle")
	}

	for i := 0; i < 5; i++ {
		e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": "wrong-password"})
	}
	if !e.s.throttle.Locked("alice") {
		t.Fatal("a real account is not tracked by the account throttle")
	}
}
