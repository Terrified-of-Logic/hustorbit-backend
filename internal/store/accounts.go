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
		RETURNING id, username, account_key, created_at`, strings.TrimSpace(nickname), hash, "acc_"+rand.Text()))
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
	err := s.db.QueryRowContext(ctx, `SELECT id, username, account_key, created_at, password_hash, legacy_credentials
		FROM users WHERE username = ? COLLATE NOCASE`, username).
		Scan(&user.ID, &user.Username, &user.Key, &createdAt, &hash, &legacy)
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
	return scanUser(s.db.QueryRowContext(ctx, `SELECT id, username, account_key, created_at
		FROM users WHERE account_key = ?`, key))
}

func (s *Store) SessionUser(ctx context.Context, hash []byte, now time.Time) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT users.id, users.username, users.account_key, users.created_at FROM sessions
		JOIN users ON sessions.user_id = users.id
		WHERE sessions.token_hash = ? AND sessions.expires_at > ?`, hash, now.Unix()))
}

func scanUser(row *sql.Row) (User, error) {
	var user User
	var createdAt int64
	err := row.Scan(&user.ID, &user.Username, &user.Key, &createdAt)
	user.CreatedAt = time.Unix(createdAt, 0)
	return user, err
}

func (s *Store) DeleteSession(ctx context.Context, hash []byte) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", hash)
	return err
}
