package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Sysinfo is what a device reports about itself.
type Sysinfo struct {
	ID, UUID                                     string
	Hostname, Username, OS, CPU, Memory, Version string
	InfoJSON                                     string
}

// Device is a registered RustDesk installation. UserID is nil while unbound.
// RefusedUser and RefusedAt describe the last login that could not claim the device
// because another account owns its ID; they are empty when there was none.
type Device struct {
	ID, UUID                                     string
	UserID                                       *int64
	UserName                                     string
	Hostname, Username, OS, CPU, Memory, Version string
	LastOnlineAt, CreatedAt                      int64
	RefusedUser                                  string
	RefusedAt                                    int64
}

const deviceCols = `d.id, d.uuid, d.user_id, COALESCE(u.name, ''), d.hostname, d.username, d.os, d.cpu, d.memory, d.version, d.last_online_at, d.created_at, d.refused_user, d.refused_at`

func scanDevices(rows *sql.Rows) ([]Device, error) {
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var uid sql.NullInt64
		if err := rows.Scan(&d.ID, &d.UUID, &uid, &d.UserName, &d.Hostname, &d.Username, &d.OS, &d.CPU, &d.Memory, &d.Version, &d.LastOnlineAt, &d.CreatedAt, &d.RefusedUser, &d.RefusedAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			d.UserID = &uid.Int64
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// conflictIfUnchanged maps "the uuid guard blocked the write" to ErrConflict.
func conflictIfUnchanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// UpsertSysinfo records a device's self-reported details. It is unauthenticated, so it
// can never change which installation an ID belongs to: a device that is already
// registered under a different uuid is left untouched and ErrConflict is returned.
// Only BindDevice, which follows a login, can move an ID to a new uuid.
func (s *Store) UpsertSysinfo(ctx context.Context, in Sysinfo) error {
	now := s.now()
	return conflictIfUnchanged(s.db.ExecContext(ctx,
		`INSERT INTO devices (id, uuid, hostname, username, os, cpu, memory, version, info_json, last_online_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   hostname = excluded.hostname, username = excluded.username, os = excluded.os, cpu = excluded.cpu,
		   memory = excluded.memory, version = excluded.version, info_json = excluded.info_json,
		   last_online_at = excluded.last_online_at
		 WHERE devices.uuid = excluded.uuid`,
		in.ID, in.UUID, in.Hostname, in.Username, in.OS, in.CPU, in.Memory, in.Version, in.InfoJSON, now, now))
}

// TouchDevice records a heartbeat. known reports whether the ID is registered at all,
// regardless of whether the uuid matched.
func (s *Store) TouchDevice(ctx context.Context, id, uuid string) (known bool, err error) {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET last_online_at = ? WHERE id = ? AND uuid = ?`, s.now(), id, uuid)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return false, err
	} else if n > 0 {
		return true, nil
	}
	var one int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM devices WHERE id = ?`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// BindDevice assigns a device to a user after that user has authenticated from it,
// creating the record from hostname and os when the device has not reported sysinfo yet.
//
// Registration through sysinfo is unauthenticated, so whoever reports an ID first holds
// its record. A login is stronger evidence than that, so a bind with a different uuid
// takes the record over when nobody owns it or when the same user owns it (a reinstall).
// The details reported under the old uuid are discarded. A record owned by another user
// is left untouched apart from a note of the refusal, and ErrConflict is returned.
func (s *Store) BindDevice(ctx context.Context, id, uuid string, userID int64, hostname, os string) error {
	now := s.now()
	const keep = `CASE WHEN devices.uuid = excluded.uuid THEN devices.%[1]s ELSE %[2]s END`
	col := func(name, replacement string) string {
		return name + " = " + fmt.Sprintf(keep, name, replacement)
	}
	err := conflictIfUnchanged(s.db.ExecContext(ctx,
		`INSERT INTO devices (id, uuid, user_id, hostname, os, last_online_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   user_id = excluded.user_id,
		   refused_user = '',
		   refused_at = 0,
		   `+col("hostname", "excluded.hostname")+`,
		   `+col("os", "excluded.os")+`,
		   `+col("username", "''")+`,
		   `+col("cpu", "''")+`,
		   `+col("memory", "''")+`,
		   `+col("version", "''")+`,
		   `+col("info_json", "'{}'")+`,
		   uuid = excluded.uuid
		 WHERE devices.uuid = excluded.uuid
		    OR devices.user_id IS NULL
		    OR devices.user_id = excluded.user_id`,
		id, uuid, userID, hostname, os, now, now))
	if errors.Is(err, ErrConflict) {
		// The user gets no message about this, so leave one for the administrator.
		if _, noteErr := s.db.ExecContext(ctx,
			`UPDATE devices SET refused_at = ?, refused_user = COALESCE((SELECT name FROM users WHERE id = ?), '')
			 WHERE id = ?`, now, userID, id); noteErr != nil {
			return noteErr
		}
	}
	return err
}

// ListUserDevices returns one page of a user's devices ordered by ID, and the total count.
func (s *Store) ListUserDevices(ctx context.Context, userID int64, offset, limit int) ([]Device, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE user_id = ?`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+deviceCols+` FROM devices d LEFT JOIN users u ON u.id = d.user_id
		 WHERE d.user_id = ? ORDER BY d.id LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	devs, err := scanDevices(rows)
	return devs, total, err
}

// ListDevices returns every device, bound or not, ordered by ID.
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+deviceCols+` FROM devices d LEFT JOIN users u ON u.id = d.user_id ORDER BY d.id`)
	if err != nil {
		return nil, err
	}
	return scanDevices(rows)
}

// DeleteDevice forgets a device.
func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id))
}

// UnbindDevice detaches a device from its user and clears any note of a refused login.
func (s *Store) UnbindDevice(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE devices SET user_id = NULL, refused_user = '', refused_at = 0 WHERE id = ?`, id))
}

// UnbindUserDevice detaches a device from userID. It returns ErrNotFound when the device
// does not exist or belongs to someone else, without telling the two apart.
func (s *Store) UnbindUserDevice(ctx context.Context, userID int64, id string) error {
	return affected(s.db.ExecContext(ctx,
		`UPDATE devices SET user_id = NULL, refused_user = '', refused_at = 0 WHERE id = ? AND user_id = ?`, id, userID))
}
