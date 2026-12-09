package server

import (
	"embed"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/SecretNest/RustDesk-API-Server/internal/auth"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

//go:embed web/index.html web/app.js web/book.js web/style.css
var web embed.FS

var userNamePattern = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

func validUserName(name string) bool { return userNamePattern.MatchString(name) }

func (s *Server) adminRoutes() {
	s.mux.HandleFunc("GET /api/admin/users", s.admin(s.adminListUsers))
	s.mux.HandleFunc("POST /api/admin/users", s.admin(s.adminCreateUser))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/password", s.admin(s.adminSetPassword))
	s.mux.HandleFunc("PUT /api/admin/users/{id}/status", s.admin(s.adminSetStatus))
	s.mux.HandleFunc("DELETE /api/admin/users/{id}", s.admin(s.adminDeleteUser))
	s.mux.HandleFunc("GET /api/admin/devices", s.admin(s.adminListDevices))
	s.mux.HandleFunc("POST /api/admin/devices/{id}/unbind", s.admin(s.adminUnbindDevice))
	s.mux.HandleFunc("DELETE /api/admin/devices/{id}", s.admin(s.adminDeleteDevice))
	s.mux.HandleFunc("PUT /api/self/password", s.authed(s.selfPassword))
	s.mux.HandleFunc("GET /api/self/devices", s.authed(s.selfDevices))
	s.mux.HandleFunc("POST /api/self/devices/{id}/unbind", s.authed(s.selfUnbindDevice))

	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin", http.StatusFound)
	})
	s.mux.HandleFunc("GET /admin", asset("web/index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /admin/app.js", asset("web/app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /admin/book.js", asset("web/book.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /admin/style.css", asset("web/style.css", "text/css; charset=utf-8"))
}

// asset serves one embedded file with headers that forbid inline script and framing.
func asset(name, contentType string) http.HandlerFunc {
	data, err := web.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache")
		w.Write(data)
	}
}

// admin requires a valid token belonging to an administrator.
func (s *Server) admin(h authedHandler) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if !u.IsAdmin {
			writeError(w, http.StatusForbidden, "Admin required!")
			return
		}
		h(w, r, u)
	})
}

type adminUser struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	IsAdmin   bool   `json:"is_admin"`
	Status    int    `json:"status"`
	CreatedAt int64  `json:"created_at"`
}

func toAdminUser(u *store.User) adminUser {
	return adminUser{ID: u.ID, Name: u.Name, IsAdmin: u.IsAdmin, Status: u.Status, CreatedAt: u.CreatedAt}
}

// pathUserID parses {id}. On failure it writes a 404 and returns false.
func pathUserID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "User not found")
		return 0, false
	}
	return id, true
}

// finish writes the outcome of a store call that may report a missing row.
func (s *Server) finish(w http.ResponseWriter, err error, missing string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, missing)
	case err != nil:
		s.fail(w, err)
	default:
		ok(w)
	}
}

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request, _ *store.User) {
	users, err := s.st.ListUsers(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]adminUser, 0, len(users))
	for i := range users {
		out = append(out, toAdminUser(&users[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request, _ *store.User) {
	var req struct {
		Name     string `json:"name"`
		Password string `json:"password"`
		IsAdmin  bool   `json:"is_admin"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !validUserName(req.Name) {
		writeError(w, http.StatusBadRequest, "User name must be 1 to 64 characters: letters, digits, and . _ @ -")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	u, err := s.st.CreateUser(r.Context(), req.Name, hash, req.IsAdmin)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "User name is already taken")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdminUser(u))
}

func (s *Server) adminSetPassword(w http.ResponseWriter, r *http.Request, _ *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.finish(w, s.st.SetUserPassword(r.Context(), id, hash), "User not found")
}

func (s *Server) adminSetStatus(w http.ResponseWriter, r *http.Request, me *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	var req struct {
		Status *int `json:"status"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Status == nil || (*req.Status != 0 && *req.Status != 1) {
		writeError(w, http.StatusBadRequest, "status must be 0 or 1")
		return
	}
	if id == me.ID && *req.Status == 0 {
		writeError(w, http.StatusBadRequest, "You cannot disable your own account")
		return
	}
	s.finish(w, s.st.SetUserStatus(r.Context(), id, *req.Status), "User not found")
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request, me *store.User) {
	id, valid := pathUserID(w, r)
	if !valid {
		return
	}
	if id == me.ID {
		writeError(w, http.StatusBadRequest, "You cannot delete your own account")
		return
	}
	s.finish(w, s.st.DeleteUser(r.Context(), id), "User not found")
}

type adminDevice struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Username     string `json:"username"`
	OS           string `json:"os"`
	Version      string `json:"version"`
	User         string `json:"user"`
	LastOnlineAt int64  `json:"last_online_at"`
	// RefusedUser and RefusedAt report the last login that could not claim this device.
	RefusedUser string `json:"refused_user"`
	RefusedAt   int64  `json:"refused_at"`
}

func (s *Server) adminListDevices(w http.ResponseWriter, r *http.Request, _ *store.User) {
	devs, err := s.st.ListDevices(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]adminDevice, 0, len(devs))
	for _, d := range devs {
		out = append(out, adminDevice{ID: d.ID, Hostname: d.Hostname, Username: d.Username, OS: d.OS, Version: d.Version, User: d.UserName, LastOnlineAt: d.LastOnlineAt, RefusedUser: d.RefusedUser, RefusedAt: d.RefusedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminUnbindDevice(w http.ResponseWriter, r *http.Request, _ *store.User) {
	s.finish(w, s.st.UnbindDevice(r.Context(), r.PathValue("id")), "Device not found")
}

func (s *Server) adminDeleteDevice(w http.ResponseWriter, r *http.Request, _ *store.User) {
	s.finish(w, s.st.DeleteDevice(r.Context(), r.PathValue("id")), "Device not found")
}

// selfPassword lets any logged-in user change their own password.
func (s *Server) selfPassword(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	// Shares the login throttle: a stolen token must not allow unlimited password guesses.
	if s.throttle.Locked(u.Name) {
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts, try again later")
		return
	}
	if !auth.CheckPassword(u.PasswordHash, req.OldPassword) {
		s.throttle.Fail(u.Name)
		writeError(w, http.StatusBadRequest, "Current password is incorrect")
		return
	}
	s.throttle.Reset(u.Name)
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.finish(w, s.st.SetUserPassword(r.Context(), u.ID, hash), "User not found")
}

// selfDevice is what a user sees about a device bound to their own account.
type selfDevice struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Username     string `json:"username"`
	OS           string `json:"os"`
	Version      string `json:"version"`
	LastOnlineAt int64  `json:"last_online_at"`
}

// maxSelfDevices bounds the own-device list; an account does not get near it by logging in.
const maxSelfDevices = 1000

// selfDevices lists the devices bound to the caller's account.
func (s *Server) selfDevices(w http.ResponseWriter, r *http.Request, u *store.User) {
	devs, _, err := s.st.ListUserDevices(r.Context(), u.ID, 0, maxSelfDevices)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]selfDevice, 0, len(devs))
	for _, d := range devs {
		out = append(out, selfDevice{ID: d.ID, Hostname: d.Hostname, Username: d.Username, OS: d.OS, Version: d.Version, LastOnlineAt: d.LastOnlineAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// selfUnbindDevice removes a device from the caller's account. The device record stays,
// unbound, and is bound again the next time someone logs in on it.
func (s *Server) selfUnbindDevice(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.finish(w, s.st.UnbindUserDevice(r.Context(), u.ID, r.PathValue("id")), "Device not found")
}
