package server

import (
	"errors"
	"net/http"

	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

const abForbidden = "Address book not found or not accessible"

func (s *Server) abRoutes() {
	s.mux.HandleFunc("POST /api/ab/settings", s.authed(s.abSettings))
	s.mux.HandleFunc("POST /api/ab/personal", s.authed(s.abPersonal))
	s.mux.HandleFunc("POST /api/ab/shared/profiles", s.authed(s.abSharedProfiles))
	s.mux.HandleFunc("POST /api/ab/peers", s.authed(s.abPeers))
	s.mux.HandleFunc("POST /api/ab/tags/{guid}", s.authed(ownBook(s.abTags)))
	s.mux.HandleFunc("POST /api/ab/peer/add/{guid}", s.authed(ownBook(s.abPeerAdd)))
	s.mux.HandleFunc("PUT /api/ab/peer/update/{guid}", s.authed(ownBook(s.abPeerUpdate)))
	s.mux.HandleFunc("DELETE /api/ab/peer/{guid}", s.authed(ownBook(s.abPeerDelete)))
	s.mux.HandleFunc("POST /api/ab/tag/add/{guid}", s.authed(ownBook(s.abTagAdd)))
	s.mux.HandleFunc("PUT /api/ab/tag/rename/{guid}", s.authed(ownBook(s.abTagRename)))
	s.mux.HandleFunc("PUT /api/ab/tag/update/{guid}", s.authed(ownBook(s.abTagUpdate)))
	s.mux.HandleFunc("DELETE /api/ab/tag/{guid}", s.authed(ownBook(s.abTagDelete)))
}

// ownBook rejects requests whose {guid} is not the caller's own address book.
func ownBook(h authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if r.PathValue("guid") != u.ABGuid {
			writeError(w, http.StatusForbidden, abForbidden)
			return
		}
		h(w, r, u)
	}
}

func (s *Server) abSettings(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]int{"max_peer_one_ab": s.maxPeers})
}

func (s *Server) abPersonal(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]string{"guid": u.ABGuid})
}

// abSharedProfiles lists shared address books. There are none.
func (s *Server) abSharedProfiles(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{"total": 0, "data": []any{}})
}

func (s *Server) abPeers(w http.ResponseWriter, r *http.Request, u *store.User) {
	if r.URL.Query().Get("ab") != u.ABGuid {
		writeError(w, http.StatusForbidden, abForbidden)
		return
	}
	offset, limit := page(r)
	peers, total, err := s.st.ListPeers(r.Context(), u.ID, offset, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "data": peers})
}

func (s *Server) abTags(w http.ResponseWriter, r *http.Request, u *store.User) {
	tags, err := s.st.ListTags(r.Context(), u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tags)
}

// peerStringFields are the peer fields the client reads into string variables without
// checking them. A value of another type would make every later pull fail on the client.
var peerStringFields = []string{
	"hash", "password", "username", "hostname", "platform", "alias", "note",
	"forceAlwaysRelay", "rdpPort", "rdpUsername", "loginName", "device_group_name",
}

// readPeer decodes a peer object and validates the fields the server relies on.
func readPeer(w http.ResponseWriter, r *http.Request) (id string, data map[string]any, valid bool) {
	if !readJSON(w, r, &data) {
		return "", nil, false
	}
	id, _ = data["id"].(string)
	if id == "" {
		writeError(w, http.StatusBadRequest, "Missing peer id")
		return "", nil, false
	}
	for _, key := range peerStringFields {
		if v, present := data[key]; present && v != nil {
			if _, isString := v.(string); !isString {
				writeError(w, http.StatusBadRequest, key+" must be a string")
				return "", nil, false
			}
		}
	}
	if v, present := data["same_server"]; present && v != nil {
		if _, isBool := v.(bool); !isBool {
			writeError(w, http.StatusBadRequest, "same_server must be true or false")
			return "", nil, false
		}
	}
	if tags, present := data["tags"]; present {
		list, isList := tags.([]any)
		if !isList {
			writeError(w, http.StatusBadRequest, "tags must be a list of strings")
			return "", nil, false
		}
		for _, tag := range list {
			if _, isString := tag.(string); !isString {
				writeError(w, http.StatusBadRequest, "tags must be a list of strings")
				return "", nil, false
			}
		}
	}
	return id, data, true
}

func (s *Server) abPeerAdd(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, data, valid := readPeer(w, r)
	if !valid {
		return
	}
	if s.maxPeers > 0 {
		exists, err := s.st.HasPeer(r.Context(), u.ID, id)
		if err != nil {
			s.fail(w, err)
			return
		}
		count, err := s.st.CountPeers(r.Context(), u.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if !exists && count >= s.maxPeers {
			// The client translates this key into its own "too many devices" message.
			writeError(w, http.StatusBadRequest, "exceed_max_devices")
			return
		}
	}
	if _, present := data["tags"]; !present {
		data["tags"] = []any{}
	}
	if err := s.st.AddPeer(r.Context(), u.ID, id, data); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abPeerUpdate(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, patch, valid := readPeer(w, r)
	if !valid {
		return
	}
	err := s.st.UpdatePeer(r.Context(), u.ID, id, patch)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Peer not found")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abPeerDelete(w http.ResponseWriter, r *http.Request, u *store.User) {
	var ids []string
	if !readJSON(w, r, &ids) {
		return
	}
	if err := s.st.DeletePeers(r.Context(), u.ID, ids); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagAdd(w http.ResponseWriter, r *http.Request, u *store.User) {
	var tag store.Tag
	if !readJSON(w, r, &tag) {
		return
	}
	if tag.Name == "" {
		writeError(w, http.StatusBadRequest, "Missing tag name")
		return
	}
	if err := s.st.PutTag(r.Context(), u.ID, tag.Name, tag.Color); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagRename(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Old == "" || req.New == "" {
		writeError(w, http.StatusBadRequest, "Missing tag name")
		return
	}
	err := s.st.RenameTag(r.Context(), u.ID, req.Old, req.New)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "Tag not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "Tag already exists")
	case err != nil:
		s.fail(w, err)
	default:
		ok(w)
	}
}

func (s *Server) abTagUpdate(w http.ResponseWriter, r *http.Request, u *store.User) {
	var tag store.Tag
	if !readJSON(w, r, &tag) {
		return
	}
	err := s.st.SetTagColor(r.Context(), u.ID, tag.Name, tag.Color)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Tag not found")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}

func (s *Server) abTagDelete(w http.ResponseWriter, r *http.Request, u *store.User) {
	var names []string
	if !readJSON(w, r, &names) {
		return
	}
	if err := s.st.DeleteTags(r.Context(), u.ID, names); err != nil {
		s.fail(w, err)
		return
	}
	ok(w)
}
