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

// The client assigns these fields to typed variables without checking them. A wrong type
// stored here would make every later pull of the address book fail on that client.
func TestABPeerFieldTypes(t *testing.T) {
	e, token, guid := abEnv(t, 0)
	resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{
		"id": "1", "hash": "", "username": "u", "hostname": "h", "platform": "Linux", "alias": "", "tags": []string{},
		"note": nil, "forceAlwaysRelay": "false", "rdpPort": "", "rdpUsername": "", "loginName": "", "device_group_name": "", "same_server": nil,
	})
	wantOK(t, resp, body)
	resp, body = e.do("PUT", "/api/ab/peer/update/"+guid, token, map[string]any{"id": "1", "same_server": true})
	wantOK(t, resp, body)

	for _, field := range []string{"hash", "password", "username", "hostname", "platform", "alias", "note", "forceAlwaysRelay", "rdpPort", "rdpUsername", "loginName", "device_group_name"} {
		for _, bad := range []any{5, true, []any{"x"}, map[string]any{"a": 1}} {
			resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "2", field: bad})
			if resp.StatusCode != 400 {
				t.Errorf("add with %s = %v: status = %d, want 400 (%s)", field, bad, resp.StatusCode, body)
			}
			resp, body = e.do("PUT", "/api/ab/peer/update/"+guid, token, map[string]any{"id": "1", field: bad})
			if resp.StatusCode != 400 {
				t.Errorf("update with %s = %v: status = %d, want 400 (%s)", field, bad, resp.StatusCode, body)
			}
		}
	}
	resp, body = e.do("PUT", "/api/ab/peer/update/"+guid, token, map[string]any{"id": "1", "same_server": "yes"})
	wantError(t, resp, body, 400)
	if total, _ := e.peers(token, guid); total != 1 {
		t.Fatalf("rejected input changed the book: total = %v", total)
	}
}

func TestABAddExistingPeerKeepsDetails(t *testing.T) {
	e, token, guid := abEnv(t, 0)
	resp, body := e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "1", "alias": "Office", "tags": []string{"work"}, "note": "n"})
	wantOK(t, resp, body)
	resp, body = e.do("POST", "/api/ab/peer/add/"+guid, token, map[string]any{"id": "1", "alias": "", "tags": []string{}, "note": "", "hostname": "pc"})
	wantOK(t, resp, body)
	_, peers := e.peers(token, guid)
	p := peers[0]
	if p["alias"] != "Office" || p["note"] != "n" || len(p["tags"].([]any)) != 1 || p["hostname"] != "pc" {
		t.Fatalf("peer after a stale add: %v", p)
	}
}
