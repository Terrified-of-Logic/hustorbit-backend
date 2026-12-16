package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrAccessConflict  = errors.New("account permissions have changed")
	ErrAccessForbidden = errors.New("cannot manage this account")
)

// AdminUser deliberately excludes credentials, grades, AI history and binding details.
type AdminUser struct {
	ID          string     `json:"id"`
	Nickname    string     `json:"nickname"`
	Role        string     `json:"role"`
	Disabled    bool       `json:"disabled"`
	Version     int64      `json:"version"`
	College     string     `json:"college"`
	Major       string     `json:"major"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastLoginAt *time.Time `json:"lastLoginAt"`
}

type UserFilter struct {
	Search, Role  string
	Disabled      *bool
	Offset, Limit int
}

func (s *Store) AdminUsers(ctx context.Context, f UserFilter) ([]AdminUser, int, error) {
	const from = ` FROM users u LEFT JOIN student_profiles p ON p.user_id=u.id
        WHERE (?='' OR u.role=?) AND (? IS NULL OR u.disabled=?) AND
        (?='' OR instr(lower(u.username),lower(?))>0 OR instr(lower(u.account_key),lower(?))>0
        OR instr(lower(p.department),lower(?))>0 OR instr(lower(p.major),lower(?))>0)`
	args := []any{f.Role, f.Role, f.Disabled, f.Disabled, f.Search, f.Search, f.Search, f.Search, f.Search}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT u.account_key,u.username,u.role,u.disabled,u.access_version,
        coalesce(p.department,''),coalesce(p.major,''),u.created_at,u.last_login_at`+from+
		` ORDER BY u.created_at DESC,u.id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []AdminUser{}
	for rows.Next() {
		var u AdminUser
		var created int64
		var last sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Nickname, &u.Role, &u.Disabled, &u.Version, &u.College, &u.Major, &created, &last); err != nil {
			return nil, 0, err
		}
		u.CreatedAt = time.Unix(created, 0).In(adminLocation)
		if last.Valid {
			at := time.Unix(last.Int64, 0).In(adminLocation)
			u.LastLoginAt = &at
		}
		items = append(items, u)
	}
	return items, total, rows.Err()
}

func (s *Store) RecordLogin(ctx context.Context, u User) error {
	return requireAffected(s.db.ExecContext(ctx, `UPDATE users SET last_login_at=unixepoch()
        WHERE account_key=? AND access_version=? AND disabled=0`, u.Key, u.AccessVersion))
}

type accountAccess struct {
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
}

// SetRole is the local provisioning command. Like a web edit, it ends existing sessions.
func (s *Store) SetRole(ctx context.Context, nickname, role string) error {
	var key string
	var version int64
	if err := s.db.QueryRowContext(ctx, `SELECT account_key,access_version FROM users WHERE username=? COLLATE NOCASE`, nickname).Scan(&key, &version); err != nil {
		return err
	}
	return s.changeAccess(ctx, nil, key, version, role, nil)
}

func (s *Store) ManageUser(ctx context.Context, actor User, key string, version int64, role string, disabled *bool) error {
	if actor.Key == key {
		return ErrAccessForbidden
	}
	return s.changeAccess(ctx, &actor, key, version, role, disabled)
}

func (s *Store) changeAccess(ctx context.Context, actor *User, key string, version int64, role string, disabled *bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	name := "CLI"
	if actor != nil {
		// Recheck under the same write lock: two admins cannot lock one another out concurrently.
		err = tx.QueryRowContext(ctx, `SELECT username FROM users WHERE account_key=? AND access_version=? AND role='admin' AND disabled=0`, actor.Key, actor.AccessVersion).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAccessForbidden
		}
		if err != nil {
			return err
		}
	}
	var before accountAccess
	var id, current int64
	err = tx.QueryRowContext(ctx, `SELECT id,role,disabled,access_version FROM users WHERE account_key=?`, key).Scan(&id, &before.Role, &before.Disabled, &current)
	if err != nil {
		return err
	}
	if current != version {
		return ErrAccessConflict
	}
	after := before
	action := "role_" + role
	if disabled != nil {
		after.Disabled = *disabled
		action = "enable"
		if *disabled {
			action = "disable"
		}
	} else {
		after.Role = role
	}
	if before == after {
		return nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET role=?, disabled=?, access_version=access_version+1 WHERE id=?`, after.Role, after.Disabled, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id); err != nil {
		return err
	}
	old, _ := json.Marshal(before)
	next, _ := json.Marshal(after)
	if err = auditCatalog(ctx, tx, name, "users", key, action, old, next); err != nil {
		return err
	}
	return tx.Commit()
}
