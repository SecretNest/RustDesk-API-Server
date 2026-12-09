package server

import (
	"errors"
	"net/http"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// dummyHash is compared against when the user does not exist, so that a login attempt
// costs the same whether or not the name is valid.
var dummyHash = func() string {
	h, err := auth.HashPassword("placeholder-password")
	if err != nil {
		panic(err)
	}
	return h
}()

func (s *Server) accountRoutes() {
	s.mux.HandleFunc("GET /api/login-options", s.loginOptions)
	s.mux.HandleFunc("POST /api/login", s.login)
	s.mux.HandleFunc("POST /api/currentUser", s.authed(s.currentUser))
	s.mux.HandleFunc("POST /api/logout", s.authed(s.logout))
}

// userPayload is the user object the client expects.
type userPayload struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	Email       string `json:"email"`
	Note        string `json:"note"`
	Status      int    `json:"status"`
	IsAdmin     bool   `json:"is_admin"`
}

func toPayload(u *store.User) userPayload {
	return userPayload{Name: u.Name, DisplayName: u.DisplayName, Email: u.Email, Note: u.Note, Status: u.Status, IsAdmin: u.IsAdmin}
}

// loginOptions lists third-party login methods. There are none.
func (s *Server) loginOptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []string{})
}

type loginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	ID         string `json:"id"`
	UUID       string `json:"uuid"`
	Type       string `json:"type"`
	DeviceInfo struct {
		OS   string `json:"os"`
		Name string `json:"name"`
	} `json:"deviceInfo"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Type != "" && req.Type != "account" {
		writeError(w, http.StatusBadRequest, "Unsupported login type")
		return
	}
	if s.throttle.Locked(req.Username) || s.decoys.Locked(req.Username) {
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts, try again later")
		return
	}
	u, err := s.st.UserByName(r.Context(), req.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	hash := dummyHash
	if u != nil {
		hash = u.PasswordHash
	}
	if !auth.CheckPassword(hash, req.Password) || u == nil {
		if u != nil {
			s.throttle.Fail(u.Name)
		} else {
			s.decoys.Fail(req.Username)
		}
		writeError(w, http.StatusUnauthorized, "Invalid username or password")
		return
	}
	if u.Status != 1 {
		writeError(w, http.StatusUnauthorized, "Account is disabled")
		return
	}
	s.throttle.Reset(req.Username)

	token, tokenHash, err := auth.NewToken()
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.st.InsertToken(r.Context(), tokenHash, u.ID, req.ID, req.UUID); err != nil {
		s.fail(w, err)
		return
	}
	s.bind(r.Context(), u, req.ID, req.UUID, req.DeviceInfo.Name, req.DeviceInfo.OS)
	writeJSON(w, http.StatusOK, map[string]any{"type": "access_token", "access_token": token, "user": toPayload(u)})
}

type deviceRef struct {
	ID   string `json:"id"`
	UUID string `json:"uuid"`
}

func (s *Server) currentUser(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req deviceRef
	if !readOptionalJSON(w, r, &req) {
		return
	}
	s.bind(r.Context(), u, req.ID, req.UUID, "", "")
	writeJSON(w, http.StatusOK, toPayload(u))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, u *store.User) {
	if err := s.st.DeleteToken(r.Context(), auth.HashToken(bearer(r))); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}
