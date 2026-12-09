package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// sysinfoVersion is what /api/sysinfo_ver reports. The client re-uploads sysinfo when it changes.
const sysinfoVersion = "1"

// Devices register themselves without authentication, so everything they send is
// bounded: IDs are limited to characters that are safe in a URL path, and details are cut.
const (
	maxDeviceUUIDBytes   = 256
	maxDeviceDetailBytes = 256
)

// deviceIDPattern covers numeric RustDesk IDs and custom IDs.
var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// validDevice reports whether an ID and uuid pair may be stored.
func validDevice(id, uuid string) bool {
	return deviceIDPattern.MatchString(id) && uuid != "" && len(uuid) <= maxDeviceUUIDBytes
}

// clip cuts s to at most maxDeviceDetailBytes without splitting a UTF-8 sequence.
func clip(s string) string {
	if len(s) <= maxDeviceDetailBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxDeviceDetailBytes], "")
}

func (s *Server) deviceRoutes() {
	s.mux.HandleFunc("POST /api/heartbeat", s.heartbeat)
	s.mux.HandleFunc("POST /api/sysinfo", s.sysinfo)
	s.mux.HandleFunc("POST /api/sysinfo_ver", s.sysinfoVer)
	s.mux.HandleFunc("GET /api/peers", s.authed(s.myDevices))
	s.mux.HandleFunc("GET /api/users", s.authed(s.accessibleUsers))
	s.mux.HandleFunc("GET /api/device-group/accessible", s.authed(s.deviceGroups))

	// Features this server does not provide. The client calls these on its own, so they
	// must answer in a shape it can parse.
	s.mux.HandleFunc("/api/audit", discard)
	s.mux.HandleFunc("/api/audit/{kind}", discard)
	s.mux.HandleFunc("POST /api/record", discard)
	s.mux.HandleFunc("POST /api/switch-grant", switchGrant)
	s.mux.HandleFunc("POST /api/oidc/auth", noOIDC)
	s.mux.HandleFunc("GET /api/oidc/auth-query", noOIDC)
}

func discard(w http.ResponseWriter, r *http.Request) { ok(w) }

// switchGrant answers the grant the client registers when the user switches sides. No
// part of this server or of the open-source rendezvous server reads such a grant, so it
// is acknowledged and dropped; any other answer makes the client log an error.
func switchGrant(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

func noOIDC(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusBadRequest, "OIDC is not supported")
}

func writeText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(text))
}

// heartbeat is sent by every device, without a token, whether or not anyone is logged in.
func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string `json:"id"`
		UUID       string `json:"uuid"`
		ModifiedAt int64  `json:"modified_at"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	resp := map[string]any{"modified_at": req.ModifiedAt}
	if validDevice(req.ID, req.UUID) {
		known, err := s.st.TouchDevice(r.Context(), req.ID, req.UUID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if !known {
			resp["sysinfo"] = true // ask the device to upload its details
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// sysinfo is sent by a device, without a token, to describe itself.
func (s *Server) sysinfo(w http.ResponseWriter, r *http.Request) {
	var raw map[string]any
	if !readJSON(w, r, &raw) {
		return
	}
	str := func(key string) string {
		v, _ := raw[key].(string)
		return v
	}
	id, uuid := str("id"), str("uuid")
	if !validDevice(id, uuid) {
		writeError(w, http.StatusBadRequest, "Missing or invalid id or uuid")
		return
	}
	// Only these known fields are kept, each cut to a fixed size.
	details := map[string]string{}
	for _, key := range []string{"hostname", "username", "os", "cpu", "memory", "version"} {
		details[key] = clip(str(key))
	}
	buf, err := json.Marshal(details)
	if err != nil {
		s.fail(w, err)
		return
	}
	in := store.Sysinfo{
		ID: id, UUID: uuid, Hostname: details["hostname"], Username: details["username"],
		OS: details["os"], CPU: details["cpu"], Memory: details["memory"], Version: details["version"],
		InfoJSON: string(buf),
	}

	err = s.st.UpsertSysinfo(r.Context(), in)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusForbidden, "This ID is registered to another device")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeText(w, "SYSINFO_UPDATED")
}

func (s *Server) sysinfoVer(w http.ResponseWriter, r *http.Request) {
	writeText(w, sysinfoVersion)
}

// devicePayload is the device object the client's device list expects.
type devicePayload struct {
	ID              string            `json:"id"`
	Info            map[string]string `json:"info"`
	Status          int               `json:"status"`
	User            string            `json:"user"`
	UserName        string            `json:"user_name"`
	DeviceGroupName string            `json:"device_group_name"`
	Note            string            `json:"note"`
}

// myDevices lists the devices bound to the caller.
func (s *Server) myDevices(w http.ResponseWriter, r *http.Request, u *store.User) {
	offset, limit := page(r)
	devs, total, err := s.st.ListUserDevices(r.Context(), u.ID, offset, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	data := make([]devicePayload, 0, len(devs))
	for _, d := range devs {
		data = append(data, devicePayload{
			ID:       d.ID,
			Info:     map[string]string{"username": d.Username, "os": d.OS, "device_name": d.Hostname},
			Status:   1,
			User:     u.Name,
			UserName: u.Name,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "data": data})
}

// accessibleUsers lists the users whose devices the caller may see: only the caller.
func (s *Server) accessibleUsers(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 1, "data": []userPayload{toPayload(u)}})
}

// deviceGroups lists device groups. There are none.
func (s *Server) deviceGroups(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 0, "data": []any{}})
}
