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
	s   *Server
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
	return &env{t: t, st: st, s: s, srv: srv}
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

// JSON null decodes into any Go value without error, so it has to be refused explicitly.
func TestNullAndTrailingBodiesAreRejected(t *testing.T) {
	e := newEnv(t)
	u := e.addUser("alice", testPassword, false)
	token := e.login("alice", testPassword)
	for _, c := range []struct {
		method, path, token string
	}{
		{"POST", "/api/login", ""},
		{"POST", "/api/heartbeat", ""},
		{"POST", "/api/sysinfo", ""},
		{"POST", "/api/currentUser", token},
		{"POST", "/api/ab/peer/add/" + u.ABGuid, token},
		{"DELETE", "/api/ab/peer/" + u.ABGuid, token},
		{"DELETE", "/api/ab/tag/" + u.ABGuid, token},
		{"POST", "/api/ab/tag/add/" + u.ABGuid, token},
		{"PUT", "/api/self/password", token},
	} {
		for _, body := range []string{"null", " null\n", `{} {}`, `[] x`} {
			resp, out := e.do(c.method, c.path, c.token, body)
			if resp.StatusCode != 400 {
				t.Errorf("%s %s with body %q: status = %d, want 400 (%s)", c.method, c.path, body, resp.StatusCode, out)
			}
		}
	}
}
