package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Tag is an address book tag with its display color (an ARGB integer chosen by the client).
type Tag struct {
	Name  string `json:"name"`
	Color int64  `json:"color"`
}

// ListPeers returns one page of a user's address book ordered by peer ID, and the total count.
// Each element is the peer's JSON object exactly as stored.
func (s *Store) ListPeers(ctx context.Context, userID int64, offset, limit int) ([]json.RawMessage, int, error) {
	total, err := s.CountPeers(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT data_json FROM ab_peers WHERE user_id = ? ORDER BY id LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, 0, err
		}
		out = append(out, json.RawMessage(data))
	}
	return out, total, rows.Err()
}

// CountPeers returns the number of peers in a user's address book.
func (s *Store) CountPeers(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ab_peers WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}

// HasPeer reports whether a peer is in a user's address book.
func (s *Store) HasPeer(ctx context.Context, userID int64, id string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddPeer adds a peer. When the peer is already in the book, the two are merged: a
// value in data replaces the stored one unless it is empty (null, "", or an empty list),
// so a client working from an out-of-date list cannot wipe an alias, tags, or a note
// that another client set. Use UpdatePeer to clear a field on purpose.
func (s *Store) AddPeer(ctx context.Context, userID int64, id string, data map[string]any) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		merged := map[string]any{}
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT data_json FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id).Scan(&raw)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal([]byte(raw), &merged); err != nil {
				return err
			}
		}
		for k, v := range data {
			if _, stored := merged[k]; stored && isEmptyValue(v) {
				continue
			}
			merged[k] = v
		}
		merged["id"] = id
		buf, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO ab_peers (user_id, id, data_json) VALUES (?, ?, ?)
			 ON CONFLICT(user_id, id) DO UPDATE SET data_json = excluded.data_json`, userID, id, string(buf))
		return err
	})
}

func isEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	}
	return false
}

// UpdatePeer overwrites the fields named in patch and leaves the others alone.
func (s *Store) UpdatePeer(ctx context.Context, userID int64, id string, patch map[string]any) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT data_json FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		data := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		for k, v := range patch {
			data[k] = v
		}
		data["id"] = id
		buf, err := json.Marshal(data)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ab_peers SET data_json = ? WHERE user_id = ? AND id = ?`, string(buf), userID, id)
		return err
	})
}

// DeletePeers removes peers; unknown IDs are ignored.
func (s *Store) DeletePeers(ctx context.Context, userID int64, ids []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM ab_peers WHERE user_id = ? AND id = ?`, userID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListTags returns a user's tags ordered by name.
func (s *Store) ListTags(ctx context.Context, userID int64) ([]Tag, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, color FROM ab_tags WHERE user_id = ? ORDER BY name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.Name, &t.Color); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PutTag adds a tag, or updates its color when it already exists.
func (s *Store) PutTag(ctx context.Context, userID int64, name string, color int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ab_tags (user_id, name, color) VALUES (?, ?, ?)
		 ON CONFLICT(user_id, name) DO UPDATE SET color = excluded.color`, userID, name, color)
	return err
}

// SetTagColor changes an existing tag's color.
func (s *Store) SetTagColor(ctx context.Context, userID int64, name string, color int64) error {
	return affected(s.db.ExecContext(ctx, `UPDATE ab_tags SET color = ? WHERE user_id = ? AND name = ?`, color, userID, name))
}

// RenameTag renames a tag and rewrites it on every peer. It returns ErrConflict when
// newName is already a tag.
func (s *Store) RenameTag(ctx context.Context, userID int64, oldName, newName string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		err := affected(tx.ExecContext(ctx, `UPDATE ab_tags SET name = ? WHERE user_id = ? AND name = ?`, newName, userID, oldName))
		if isConstraint(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return rewritePeerTags(ctx, tx, userID, func(tag string) (string, bool) {
			if tag == oldName {
				return newName, true
			}
			return tag, true
		})
	})
}

// DeleteTags removes tags and strips them from every peer; unknown names are ignored.
func (s *Store) DeleteTags(ctx context.Context, userID int64, names []string) error {
	gone := map[string]bool{}
	for _, n := range names {
		gone[n] = true
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, n := range names {
			if _, err := tx.ExecContext(ctx, `DELETE FROM ab_tags WHERE user_id = ? AND name = ?`, userID, n); err != nil {
				return err
			}
		}
		return rewritePeerTags(ctx, tx, userID, func(tag string) (string, bool) { return tag, !gone[tag] })
	})
}

// rewritePeerTags maps every tag on every peer through fn; fn returns keep=false to drop a tag.
func rewritePeerTags(ctx context.Context, tx *sql.Tx, userID int64, fn func(tag string) (out string, keep bool)) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, data_json FROM ab_peers WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	// Read everything before writing: the transaction owns the only connection.
	type row struct{ id, data string }
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.data); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		data := map[string]any{}
		if err := json.Unmarshal([]byte(r.data), &data); err != nil {
			return err
		}
		old, ok := data["tags"].([]any)
		if !ok || len(old) == 0 {
			continue
		}
		tags := []any{}
		changed := false
		for _, v := range old {
			name, isString := v.(string)
			if !isString {
				tags = append(tags, v)
				continue
			}
			out, keep := fn(name)
			if !keep {
				changed = true
				continue
			}
			if out != name {
				changed = true
			}
			tags = append(tags, out)
		}
		if !changed {
			continue
		}
		data["tags"] = tags
		buf, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ab_peers SET data_json = ? WHERE user_id = ? AND id = ?`, string(buf), userID, r.id); err != nil {
			return err
		}
	}
	return nil
}
