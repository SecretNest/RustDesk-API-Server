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

// Anyone can register an ID through the unauthenticated sysinfo endpoint. That must not
// keep the real device, whose owner can log in, out of the owner's device list.
func TestLoginReclaimsSquattedID(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", testPassword, false)
	e.addUser("bob", testPassword, false)
	e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "squatter", "evil"))

	resp, body := e.do("POST", "/api/login", "", map[string]any{
		"username": "alice", "password": testPassword, "id": "100", "uuid": "real", "type": "account",
		"deviceInfo": map[string]any{"os": "linux", "type": "client", "name": "alice-pc"},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	alice := obj(t, body)["access_token"].(string)

	_, body = e.do("GET", "/api/peers?current=1&pageSize=100", alice, nil)
	m := obj(t, body)
	if m["total"] != float64(1) {
		t.Fatalf("alice's own device is missing from her list: %s", body)
	}
	info := m["data"].([]any)[0].(map[string]any)["info"].(map[string]any)
	if info["device_name"] != "alice-pc" || info["username"] != "" {
		t.Fatalf("the squatter's details are shown for alice's device: %v", info)
	}

	resp, body = e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "real", "alice-pc"))
	if resp.StatusCode != 200 || string(body) != "SYSINFO_UPDATED" {
		t.Fatalf("real device sysinfo after login: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do("POST", "/api/sysinfo", "", sysinfoBody("100", "squatter", "evil"))
	wantError(t, resp, body, 403)

	// Another account cannot pull alice's device into its own list by claiming the ID.
	resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "bob", "password": testPassword, "id": "100", "uuid": "bobs", "type": "account"})
	if resp.StatusCode != 200 {
		t.Fatalf("bob's login itself must still succeed: %d %s", resp.StatusCode, body)
	}
	bob := obj(t, body)["access_token"].(string)
	_, body = e.do("GET", "/api/peers", bob, nil)
	if obj(t, body)["total"] != float64(0) {
		t.Fatalf("bob took over alice's device: %s", body)
	}
	_, body = e.do("GET", "/api/peers", alice, nil)
	if obj(t, body)["total"] != float64(1) {
		t.Fatalf("alice lost her device: %s", body)
	}
}

// Device registration is unauthenticated, so what it stores must be bounded and every
// stored ID must be one the admin page can address in a URL.
func TestDeviceRegistrationIsBounded(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", testPassword, true)
	long := strings.Repeat("h", 100000)

	for _, id := range []string{"..", ".", "a/b", "a b", "<x>", strings.Repeat("9", 33)} {
		resp, body := e.do("POST", "/api/sysinfo", "", sysinfoBody(id, "u", "pc"))
		wantError(t, resp, body, 400)
		resp, body = e.do("POST", "/api/heartbeat", "", map[string]any{"id": id, "uuid": "u"})
		if resp.StatusCode != 200 {
			t.Fatalf("heartbeat with id %q: %d %s", id, resp.StatusCode, body)
		}
		// A login from such an "ID" still succeeds; it just registers nothing.
		resp, body = e.do("POST", "/api/login", "", map[string]any{"username": "root", "password": testPassword, "id": id, "uuid": "u"})
		if resp.StatusCode != 200 {
			t.Fatalf("login with id %q: %d %s", id, resp.StatusCode, body)
		}
	}
	resp, body := e.do("POST", "/api/sysinfo", "", sysinfoBody("100", long, "pc"))
	wantError(t, resp, body, 400)

	// Ordinary IDs, numeric or custom, are accepted; oversized details are cut, not stored.
	big := sysinfoBody("100", "u100", long)
	big["os"], big["username"], big["cpu"], big["memory"], big["version"], big["extra"] = long, long, long, long, long, long
	resp, body = e.do("POST", "/api/sysinfo", "", big)
	if resp.StatusCode != 200 || string(body) != "SYSINFO_UPDATED" {
		t.Fatalf("sysinfo with long details: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do("POST", "/api/sysinfo", "", sysinfoBody("My_PC-01", "u2", "pc"))
	if resp.StatusCode != 200 {
		t.Fatalf("custom ID rejected: %d %s", resp.StatusCode, body)
	}

	admin := e.login("root", testPassword)
	resp, body = e.do("GET", "/api/admin/devices", admin, nil)
	devs := list(t, body)
	if resp.StatusCode != 200 || len(devs) != 2 {
		t.Fatalf("want exactly the two valid devices, got %d: %.200s", len(devs), body)
	}
	if len(body) > 8000 {
		t.Fatalf("device list is %d bytes for two devices; details were not capped", len(body))
	}
	if got := devs[0]["hostname"].(string); len(got) != 256 {
		t.Fatalf("hostname stored with %d bytes, want it cut to 256", len(got))
	}
}

// The client registers a grant when the user switches sides and logs an error unless the
// answer says it was accepted. Nothing here uses the grant.
func TestSwitchGrantIsAccepted(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("POST", "/api/switch-grant", "", map[string]any{"id": "1", "switch_code_verifier": "v", "timestamp": "1", "signature": "s"})
	if resp.StatusCode != 200 || obj(t, body)["accepted"] != true {
		t.Fatalf("switch-grant: %d %s", resp.StatusCode, body)
	}
}
