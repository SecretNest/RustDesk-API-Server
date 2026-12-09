package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
)

// User is an account. Status is 1 for active and 0 for disabled.
type User struct {
	ID           int64
	Name         string
	PasswordHash string
	DisplayName  string
	Email        string
	Note         string
	IsAdmin      bool
	Status       int
	ABGuid       string
	CreatedAt    int64
}

const userCols = `u.id, u.name, u.password_hash, u.display_name, u.email, u.note, u.is_admin, u.status, u.ab_guid, u.created_at`

type scanner interface{ Scan(dest ...any) error }

func scanUser(row scanner) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.PasswordHash, &u.DisplayName, &u.Email, &u.Note, &u.IsAdmin, &u.Status, &u.ABGuid, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// newGUID returns a random version 4 UUID.
func newGUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// CreateUser adds an active user. It returns ErrConflict when the name is taken.
func (s *Store) CreateUser(ctx context.Context, name, passwordHash string, isAdmin bool) (*User, error) {
	guid, err := newGUID()
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (name, password_hash, is_admin, ab_guid, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, passwordHash, isAdmin, guid, s.now())
	if isConstraint(err) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

// UserByName looks a user up case-insensitively.
func (s *Store) UserByName(ctx context.Context, name string) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.name = ?`, name))
}

// UserByID looks a user up by primary key.
func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = ?`, id))
}

// ListUsers returns every user ordered by name.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users u ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, *u)
	}
	return users, rows.Err()
}

// CountUsers returns the number of users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// SetUserPassword replaces the password hash and revokes all of the user's tokens.
func (s *Store) SetUserPassword(ctx context.Context, id int64, hash string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id)
		return err
	})
}

// SetUserStatus enables (1) or disables (0) a user. Disabling revokes the user's tokens.
func (s *Store) SetUserStatus(ctx context.Context, id int64, status int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, id)); err != nil {
			return err
		}
		if status == 1 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id)
		return err
	})
}

// DeleteUser removes a user. Tokens and the address book go with it; devices are unbound.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id))
}

// tokenIdleSeconds is how long a token stays valid without being used.
const tokenIdleSeconds = 180 * 24 * 3600

// InsertToken stores the hash of a newly issued access token. A token issued earlier to
// the same user on the same device is replaced, and tokens that have gone unused for
// too long are removed, so the table does not grow with every login.
func (s *Store) InsertToken(ctx context.Context, tokenHash string, userID int64, deviceID, deviceUUID string) error {
	now := s.now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		if deviceID != "" {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM tokens WHERE user_id = ? AND device_id = ? AND device_uuid = ?`, userID, deviceID, deviceUUID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE last_used_at < ?`, now-tokenIdleSeconds); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO tokens (token_hash, user_id, device_id, device_uuid, created_at, last_used_at) VALUES (?, ?, ?, ?, ?, ?)`,
			tokenHash, userID, deviceID, deviceUUID, now, now)
		return err
	})
}

// UserByTokenHash returns the owner of a token, or ErrNotFound when the token is unknown
// or has gone unused for longer than tokenIdleSeconds.
func (s *Store) UserByTokenHash(ctx context.Context, tokenHash string) (*User, error) {
	var lastUsed int64
	now := s.now()
	row := s.db.QueryRowContext(ctx,
		`SELECT `+userCols+`, t.last_used_at FROM tokens t JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = ? AND t.last_used_at >= ?`, tokenHash, now-tokenIdleSeconds)
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.PasswordHash, &u.DisplayName, &u.Email, &u.Note, &u.IsAdmin, &u.Status, &u.ABGuid, &u.CreatedAt, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Refresh at most hourly so that reads do not turn into a write per request.
	if now-lastUsed > 3600 {
		if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE token_hash = ?`, now, tokenHash); err != nil {
			return nil, err
		}
	}
	return &u, nil
}

// DeleteToken revokes one token. Revoking an unknown token is not an error.
func (s *Store) DeleteToken(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE token_hash = ?`, tokenHash)
	return err
}
