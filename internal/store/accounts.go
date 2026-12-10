package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidUsername = errors.New("昵称须为 2–20 个字符")
	ErrInvalidPassword = errors.New("密码须至少 6 个字符，且不超过 72 字节")
	ErrUsernameInUse   = errors.New("昵称已注册")
	ErrCredentials     = errors.New("invalid username or password")
)

type User struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Key       string    `json:"-"`
	CreatedAt time.Time `json:"-"`
	Role      string    `json:"-"`
}

func ValidateCredentials(nickname, password string) error {
	if length := utf8.RuneCountInString(strings.TrimSpace(nickname)); length < 2 || length > 20 {
		return ErrInvalidUsername
	}
	if utf8.RuneCountInString(password) < 6 || len(password) > 72 {
		return ErrInvalidPassword
	}
	return nil
}

func (s *Store) CreateUser(ctx context.Context, nickname, password string) (User, error) {
	if err := ValidateCredentials(nickname, password); err != nil {
		return User{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	user, err := scanUser(s.db.QueryRowContext(ctx, `INSERT INTO users (username, password_hash, account_key, created_at)
		VALUES (?, ?, ?, unixepoch()) ON CONFLICT (username COLLATE NOCASE) DO NOTHING
		RETURNING id, username, account_key, created_at, role`, strings.TrimSpace(nickname), hash, "acc_"+rand.Text()))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUsernameInUse
	}
	return user, err
}

func (s *Store) Authenticate(ctx context.Context, username, password string) (User, error) {
	username = strings.TrimSpace(username)
	validationErr := ValidateCredentials(username, password)
	if validationErr != nil && (len(username) < 3 || len(username) > 64 || len(password) < 8 || len(password) > 72) {
		return User{}, validationErr
	}
	var user User
	var hash []byte
	var createdAt int64
	var legacy bool
	err := s.db.QueryRowContext(ctx, `SELECT id, username, account_key, created_at, password_hash, legacy_credentials, role
		FROM users WHERE username = ? COLLATE NOCASE`, username).
		Scan(&user.ID, &user.Username, &user.Key, &createdAt, &hash, &legacy, &user.Role)
	if errors.Is(err, sql.ErrNoRows) {
		// Run the same bcrypt work for missing and existing accounts.
		hash = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")
	} else if err != nil {
		return User{}, err
	}
	matches := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil && user.ID != 0
	// Grandfather only an existing, verified credential from the old schema.
	if validationErr != nil && (!legacy || !matches) {
		return User{}, validationErr
	}
	if !matches {
		return User{}, ErrCredentials
	}
	user.CreatedAt = time.Unix(createdAt, 0)
	return user, nil
}

func (s *Store) UserByKey(ctx context.Context, key string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT id, username, account_key, created_at, role
		FROM users WHERE account_key = ?`, key))
}

func (s *Store) SessionUser(ctx context.Context, hash []byte, now time.Time) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT users.id, users.username, users.account_key, users.created_at, users.role FROM sessions
		JOIN users ON sessions.user_id = users.id
		WHERE sessions.token_hash = ? AND sessions.expires_at > ?`, hash, now.Unix()))
}

func scanUser(row *sql.Row) (User, error) {
	var user User
	var createdAt int64
	err := row.Scan(&user.ID, &user.Username, &user.Key, &createdAt, &user.Role)
	user.CreatedAt = time.Unix(createdAt, 0)
	return user, err
}

func (s *Store) DeleteSession(ctx context.Context, hash []byte) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", hash)
	return err
}

func (s *Store) SetRole(ctx context.Context, nickname, role string) error {
	return requireAffected(s.db.ExecContext(ctx, "UPDATE users SET role = ? WHERE username = ? COLLATE NOCASE", role, nickname))
}

// ChangePassword 校验旧密码后写入新密码，并让此前签发的所有 token 失效。
// 返回的 validAfter 是新的失效分界（Unix 秒），新 token 的签发时间必须不早于它。
func (s *Store) ChangePassword(ctx context.Context, userID int64, current, next string) (validAfter int64, err error) {
	if utf8.RuneCountInString(next) < 6 || len(next) > 72 {
		return 0, ErrInvalidPassword
	}
	var hash []byte
	if err := s.db.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id = ?", userID).Scan(&hash); err != nil {
		return 0, err
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(current)) != nil {
		return 0, ErrCredentials
	}
	nextHash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return 0, err
	}
	validAfter = time.Now().Unix()
	_, err = s.db.ExecContext(ctx, "UPDATE users SET password_hash = ?, legacy_credentials = 0, tokens_valid_after = ? WHERE id = ?",
		nextHash, validAfter, userID)
	return validAfter, err
}

// TokensValidAfter 返回该用户 token 的最早有效签发时间（Unix 秒）。
func (s *Store) TokensValidAfter(ctx context.Context, userID int64) (int64, error) {
	var validAfter int64
	err := s.db.QueryRowContext(ctx, "SELECT tokens_valid_after FROM users WHERE id = ?", userID).Scan(&validAfter)
	return validAfter, err
}

func (s *Store) TokenRevoked(ctx context.Context, hash []byte) (bool, error) {
	var revoked bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM revoked_tokens WHERE token_hash = ? AND expires_at > unixepoch())", hash).Scan(&revoked)
	return revoked, err
}

func (s *Store) RevokeToken(ctx context.Context, userID int64, hash []byte, expires int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM revoked_tokens WHERE expires_at <= unixepoch()"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO revoked_tokens (user_id,token_hash,expires_at) VALUES (?,?,?)", userID, hash, expires); err != nil {
		return err
	}
	return tx.Commit()
}
