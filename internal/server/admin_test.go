package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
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
	scripts := []string{"/admin/app.js", "/admin/book.js"}
	assets := map[string]string{
		"/admin":           "text/html; charset=utf-8",
		"/admin/style.css": "text/css; charset=utf-8",
	}
	for _, path := range scripts {
		assets[path] = "text/javascript; charset=utf-8"
	}
	for path, contentType := range assets {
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

	_, html := e.do("GET", "/admin", "", nil)
	for _, path := range scripts {
		_, js := e.do("GET", path, "", nil)
		for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
			if strings.Contains(string(js), sink) {
				t.Errorf("%s uses %s; untrusted strings must go through textContent", path, sink)
			}
		}
		// Browser prompt/confirm/alert boxes are replaced by dialogs in the page.
		for _, box := range []string{"prompt(", "confirm(", "alert("} {
			if strings.Contains(string(js), box) {
				t.Errorf("%s uses the browser's %s box", path, strings.TrimSuffix(box, "("))
			}
		}
		if !strings.Contains(string(html), `<script src="`+path+`"></script>`) {
			t.Errorf("index.html does not load %s", path)
		}
	}
	if strings.Contains(string(html), "<script>") || strings.Contains(string(html), "onclick=") || strings.Contains(string(html), "style=") {
		t.Error("index.html contains inline script or style, which the Content-Security-Policy blocks")
	}

	// Every signed-in user can manage their own address book from the page, through the
	// same endpoints the RustDesk client uses.
	_, book := e.do("GET", "/admin/book.js", "", nil)
	for _, endpoint := range []string{"/api/ab/personal", "/api/ab/peers", "/api/ab/tags/", "/api/ab/peer/add/", "/api/ab/peer/update/", "/api/ab/peer/", "/api/ab/tag/add/", "/api/ab/tag/rename/", "/api/ab/tag/update/", "/api/ab/tag/"} {
		if !strings.Contains(string(book), endpoint) {
			t.Errorf("book.js does not use %s", endpoint)
		}
	}
	if !strings.Contains(string(html), "Address book") {
		t.Error("the page has no address book view")
	}

	// The page shows and hides its views with the hidden attribute. Author rules such as
	// "form { display: flex }" override that attribute unless the stylesheet restores it.
	_, css := e.do("GET", "/admin/style.css", "", nil)
	if !strings.Contains(string(css), "[hidden] { display: none !important; }") {
		t.Error("style.css must keep [hidden] elements hidden; the login form stays visible after login otherwise")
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

// A stolen token must not allow unlimited guesses at the account's password.
func TestSelfPasswordChangeIsThrottled(t *testing.T) {
	e, _, user := adminEnv(t)
	for i := 0; i < 5; i++ {
		resp, body := e.do("PUT", "/api/self/password", user, map[string]any{"old_password": "wrong-password", "new_password": "newpassword1"})
		wantError(t, resp, body, 400)
	}
	resp, body := e.do("PUT", "/api/self/password", user, map[string]any{"old_password": testPassword, "new_password": "newpassword1"})
	wantError(t, resp, body, 429)
	// The password was not changed by the throttled request.
	u, err := e.st.UserByName(context.Background(), "alice")
	if err != nil || !auth.CheckPassword(u.PasswordHash, testPassword) {
		t.Fatalf("password changed while throttled: %v", err)
	}
}

func TestAdminSeesRefusedLogin(t *testing.T) {
	e, admin, _ := adminEnv(t)
	e.addUser("bob", testPassword, false)
	e.do("POST", "/api/login", "", map[string]any{"username": "alice", "password": testPassword, "id": "100", "uuid": "real"})
	e.do("POST", "/api/login", "", map[string]any{"username": "bob", "password": testPassword, "id": "100", "uuid": "other"})

	_, body := e.do("GET", "/api/admin/devices", admin, nil)
	d := list(t, body)[0]
	if d["user"] != "alice" || d["refused_user"] != "bob" || d["refused_at"].(float64) == 0 {
		t.Fatalf("refused login is not visible to the administrator: %v", d)
	}
	_, js := e.do("GET", "/admin/app.js", "", nil)
	if !strings.Contains(string(js), "refused_user") {
		t.Error("the admin page does not show refused logins")
	}
}

// Every user, administrator or not, can see the devices bound to their own account on
// the page and remove one from the account. Nobody can see or touch another user's.
func TestSelfDevices(t *testing.T) {
	e, _, _ := adminEnv(t)
	e.addUser("bob", testPassword, false)
	login := func(name, id, uuid string) string {
		resp, body := e.do("POST", "/api/login", "", map[string]any{"username": name, "password": testPassword, "id": id, "uuid": uuid, "type": "account"})
		if resp.StatusCode != 200 {
			t.Fatalf("login: %d %s", resp.StatusCode, body)
		}
		return obj(t, body)["access_token"].(string)
	}
	e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "u100", "alice-pc"))
	alice := login("alice", "100", "u100")
	login("alice", "101", "u101")
	bob := login("bob", "200", "u200")

	resp, body := e.do("GET", "/api/self/devices", alice, nil)
	devs := list(t, body)
	if resp.StatusCode != 200 || len(devs) != 2 || devs[0]["id"] != "100" || devs[1]["id"] != "101" {
		t.Fatalf("alice's devices: %d %s", resp.StatusCode, body)
	}
	if devs[0]["hostname"] != "alice-pc" || devs[0]["os"] != "Linux / Ubuntu 26.04" || devs[0]["version"] != "1.5.5" || devs[0]["last_online_at"].(float64) == 0 {
		t.Fatalf("device details: %v", devs[0])
	}
	for _, internal := range []string{"refused_user", "refused_at", "user", "uuid"} {
		if _, present := devs[0][internal]; present {
			t.Errorf("own-device list exposes %q", internal)
		}
	}
	resp, body = e.do("GET", "/api/self/devices", "", nil)
	wantError(t, resp, body, 401)

	// Bob can neither see nor remove alice's device, and cannot learn that it exists.
	resp, body = e.do("POST", "/api/self/devices/100/unbind", bob, nil)
	wantError(t, resp, body, 404)
	resp, body = e.do("POST", "/api/self/devices/does-not-exist/unbind", bob, nil)
	wantError(t, resp, body, 404)
	resp, body = e.do("POST", "/api/self/devices/100/unbind", "", nil)
	wantError(t, resp, body, 401)

	resp, body = e.do("POST", "/api/self/devices/100/unbind", alice, nil)
	wantOK(t, resp, body)
	_, body = e.do("GET", "/api/self/devices", alice, nil)
	if devs := list(t, body); len(devs) != 1 || devs[0]["id"] != "101" {
		t.Fatalf("after removing 100: %s", body)
	}
	_, body = e.do("GET", "/api/self/devices", bob, nil)
	if devs := list(t, body); len(devs) != 1 || devs[0]["id"] != "200" {
		t.Fatalf("bob's devices changed: %s", body)
	}
	// The device still exists, unbound; removing it again is a 404 for alice.
	resp, body = e.do("POST", "/api/self/devices/100/unbind", alice, nil)
	wantError(t, resp, body, 404)

	_, js := e.do("GET", "/admin/app.js", "", nil)
	_, html := e.do("GET", "/admin", "", nil)
	if !strings.Contains(string(js), "/api/self/devices") || !strings.Contains(string(html), "My devices") {
		t.Error("the page does not show the user's own devices")
	}
}
