package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func peerMaps(t *testing.T, raws []json.RawMessage) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(raws))
	for i, r := range raws {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func tagsOf(p map[string]any) []string {
	out := []string{}
	list, _ := p["tags"].([]any)
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

func TestPeersCRUD(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	b := mustUser(t, s, "bob", false)

	put := func(uid int64, id string, data map[string]any) {
		t.Helper()
		if err := s.AddPeer(ctx, uid, id, data); err != nil {
			t.Fatal(err)
		}
	}
	put(a.ID, "222", map[string]any{"id": "222", "alias": "two", "tags": []any{"work"}, "rdpPort": "3389"})
	put(a.ID, "111", map[string]any{"id": "111", "hostname": "one"})
	put(b.ID, "999", map[string]any{"id": "999"})

	raws, total, err := s.ListPeers(ctx, a.ID, 0, 100)
	if err != nil || total != 2 {
		t.Fatalf("ListPeers total = %d, %v", total, err)
	}
	peers := peerMaps(t, raws)
	if peers[0]["id"] != "111" || peers[1]["id"] != "222" {
		t.Fatalf("not ordered by id: %v", peers)
	}
	if peers[1]["rdpPort"] != "3389" {
		t.Fatalf("unknown field was not preserved: %v", peers[1])
	}

	raws, total, _ = s.ListPeers(ctx, a.ID, 1, 1)
	if total != 2 || len(raws) != 1 || peerMaps(t, raws)[0]["id"] != "222" {
		t.Fatalf("pagination wrong: total = %d, page = %s", total, raws)
	}

	if err := s.UpdatePeer(ctx, a.ID, "222", map[string]any{"note": "n", "alias": "TWO"}); err != nil {
		t.Fatal(err)
	}
	raws, _, _ = s.ListPeers(ctx, a.ID, 1, 1)
	p := peerMaps(t, raws)[0]
	if p["alias"] != "TWO" || p["note"] != "n" || p["rdpPort"] != "3389" || !reflect.DeepEqual(tagsOf(p), []string{"work"}) {
		t.Fatalf("update did not merge: %v", p)
	}
	if err := s.UpdatePeer(ctx, a.ID, "nope", map[string]any{"note": "n"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown peer: err = %v, want ErrNotFound", err)
	}
	if err := s.UpdatePeer(ctx, b.ID, "222", map[string]any{"note": "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update through another user: err = %v, want ErrNotFound", err)
	}

	has, err := s.HasPeer(ctx, a.ID, "111")
	if err != nil || !has {
		t.Fatalf("HasPeer = %v, %v", has, err)
	}
	if err := s.DeletePeers(ctx, a.ID, []string{"111", "missing"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CountPeers(ctx, a.ID)
	if err != nil || n != 1 {
		t.Fatalf("CountPeers = %d, %v", n, err)
	}
	if n, _ := s.CountPeers(ctx, b.ID); n != 1 {
		t.Fatalf("bob's book was touched: %d peers", n)
	}
}

func TestEmptyListsAreNotNil(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	raws, total, err := s.ListPeers(ctx, a.ID, 0, 100)
	if err != nil || total != 0 || raws == nil {
		t.Fatalf("ListPeers = %v, %d, %v", raws, total, err)
	}
	tags, err := s.ListTags(ctx, a.ID)
	if err != nil || tags == nil {
		t.Fatalf("ListTags = %v, %v", tags, err)
	}
	devs, _, err := s.ListUserDevices(ctx, a.ID, 0, 100)
	if err != nil || devs == nil {
		t.Fatalf("ListUserDevices = %v, %v", devs, err)
	}
}

func TestTags(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	for name, color := range map[string]int64{"work": 1, "home": 2, "old": 3} {
		if err := s.PutTag(ctx, a.ID, name, color); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddPeer(ctx, a.ID, "1", map[string]any{"id": "1", "tags": []any{"work", "old"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPeer(ctx, a.ID, "2", map[string]any{"id": "2"}); err != nil {
		t.Fatal(err)
	}

	if err := s.SetTagColor(ctx, a.ID, "home", 4294967295); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTagColor(ctx, a.ID, "nope", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("color of unknown tag: err = %v, want ErrNotFound", err)
	}
	if err := s.RenameTag(ctx, a.ID, "work", "office"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameTag(ctx, a.ID, "office", "home"); !errors.Is(err, ErrConflict) {
		t.Fatalf("rename onto existing tag: err = %v, want ErrConflict", err)
	}
	if err := s.RenameTag(ctx, a.ID, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown tag: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteTags(ctx, a.ID, []string{"old", "missing"}); err != nil {
		t.Fatal(err)
	}

	tags, err := s.ListTags(ctx, a.ID)
	want := []Tag{{Name: "home", Color: 4294967295}, {Name: "office", Color: 1}}
	if err != nil || !reflect.DeepEqual(tags, want) {
		t.Fatalf("ListTags = %+v, %v; want %+v", tags, err, want)
	}
	raws, _, _ := s.ListPeers(ctx, a.ID, 0, 100)
	peers := peerMaps(t, raws)
	if got := tagsOf(peers[0]); !reflect.DeepEqual(got, []string{"office"}) {
		t.Fatalf("peer 1 tags = %v, want [office]", got)
	}
}

// A client whose list is out of date may add a peer that another client already added
// and described. The details already there must survive the empty fields it sends.
func TestAddPeerKeepsExistingDetails(t *testing.T) {
	s := newStore(t)
	a := mustUser(t, s, "alice", false)
	first := map[string]any{"id": "1", "alias": "Office", "tags": []any{"work"}, "note": "n", "hash": "h", "hostname": "old"}
	if err := s.AddPeer(ctx, a.ID, "1", first); err != nil {
		t.Fatal(err)
	}
	stale := map[string]any{"id": "1", "alias": "", "tags": []any{}, "note": "", "hash": nil, "hostname": "new", "platform": "Linux"}
	if err := s.AddPeer(ctx, a.ID, "1", stale); err != nil {
		t.Fatal(err)
	}
	raws, total, _ := s.ListPeers(ctx, a.ID, 0, 10)
	p := peerMaps(t, raws)[0]
	if total != 1 || p["alias"] != "Office" || p["note"] != "n" || p["hash"] != "h" || !reflect.DeepEqual(tagsOf(p), []string{"work"}) {
		t.Fatalf("existing details were wiped: %v", p)
	}
	if p["hostname"] != "new" || p["platform"] != "Linux" {
		t.Fatalf("new values were not applied: %v", p)
	}
	if stale["alias"] != "" {
		t.Fatal("AddPeer modified the caller's map")
	}
	if err := s.AddPeer(ctx, a.ID, "1", map[string]any{"id": "1", "alias": "Renamed"}); err != nil {
		t.Fatal(err)
	}
	raws, _, _ = s.ListPeers(ctx, a.ID, 0, 10)
	if p := peerMaps(t, raws)[0]; p["alias"] != "Renamed" || p["note"] != "n" {
		t.Fatalf("a non-empty value must replace the old one: %v", p)
	}
}
