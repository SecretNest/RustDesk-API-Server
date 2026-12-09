// Package server implements the HTTP API that the RustDesk client talks to,
// plus a small administration API and page.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// maxBody caps every request body the server reads.
const maxBody = 1 << 20

// Options configures a Server.
type Options struct {
	Store         *store.Store
	MaxPeersPerAB int // 0 means unlimited
	Logger        *slog.Logger
}

// Server holds the HTTP handlers.
type Server struct {
	st       *store.Store
	maxPeers int
	log      *slog.Logger
	// throttle counts failed logins for existing accounts. Its size is bounded by the
	// number of accounts, so it cannot be flooded.
	throttle *auth.Throttle
	// decoys counts failed logins for names that are not accounts, so that they get the
	// same answers as real ones. Flooding it affects only invented names.
	decoys *auth.Throttle
	mux    *http.ServeMux
}

// New builds a Server.
func New(o Options) *Server {
	s := &Server{
		st:       o.Store,
		maxPeers: o.MaxPeersPerAB,
		log:      o.Logger,
		throttle: auth.NewThrottle(5, 5*time.Minute, time.Now),
		decoys:   auth.NewThrottle(5, 5*time.Minute, time.Now),
		mux:      http.NewServeMux(),
	}
	s.routes()
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	// Catch-all: anything under /api/ that no other pattern claims, including a known
	// path with the wrong method, gets a JSON 404 and never an HTML or plain-text page.
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "Not found")
	})
	s.accountRoutes()
	s.abRoutes()
	s.deviceRoutes()
	s.adminRoutes()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ok writes the success response of an action endpoint: 200 with an empty body.
func ok(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) }

// readJSON decodes the request body into dst. On failure it writes a 400 and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeBody(w, r, dst, false)
}

// readOptionalJSON is readJSON for endpoints whose body may be absent.
func readOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeBody(w, r, dst, true)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	body = bytes.TrimSpace(body)
	switch {
	case err != nil:
	case len(body) == 0:
		if optional {
			return true
		}
	case bytes.Equal(body, []byte("null")):
		// null decodes into anything without error; no endpoint accepts it.
	case json.Unmarshal(body, dst) == nil:
		return true
	}
	writeError(w, http.StatusBadRequest, "Invalid request body")
	return false
}

// fail logs an unexpected error and hides its details from the caller.
func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("internal error", "err", err)
	writeError(w, http.StatusInternalServerError, "Internal server error")
}

type authedHandler func(http.ResponseWriter, *http.Request, *store.User)

func bearer(r *http.Request) string {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		return ""
	}
	return token
}

// authed requires a valid token belonging to an active user.
func (s *Server) authed(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearer(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		u, err := s.st.UserByTokenHash(r.Context(), auth.HashToken(token))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		if u.Status != 1 {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		h(w, r, u)
	}
}

// page reads the client's 1-based pagination parameters, tolerating missing or absurd values.
func page(r *http.Request) (offset, limit int) {
	q := r.URL.Query()
	current, _ := strconv.Atoi(q.Get("current"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if current < 1 || current > 1_000_000 {
		current = 1
	}
	if size < 1 {
		size = 100
	}
	if size > 1000 {
		size = 1000
	}
	return (current - 1) * size, size
}

// bind attaches the calling device to the user. Failures are logged, never returned:
// a login must not fail because the device record could not be updated.
func (s *Server) bind(ctx context.Context, u *store.User, id, uuid, hostname, os string) {
	if !validDevice(id, uuid) {
		return
	}
	err := s.st.BindDevice(ctx, id, uuid, u.ID, clip(hostname), clip(os))
	if errors.Is(err, store.ErrConflict) {
		s.log.Warn("device not bound: ID is registered with a different uuid", "id", id, "user", u.Name)
	} else if err != nil {
		s.log.Error("bind device", "id", id, "err", err)
	}
}
