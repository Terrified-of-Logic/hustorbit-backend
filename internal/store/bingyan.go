package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrBingyanBindingChanged = errors.New("bingyan connection changed")

type BingyanBinding struct {
	UserID     int64
	Generation string
	Cipher     []byte
	KeyVersion int
	KeyMasked  string
	Status     string
	UpdatedAt  time.Time
}

func (s *Store) BingyanBinding(ctx context.Context, userID int64) (BingyanBinding, error) {
	binding := BingyanBinding{UserID: userID, Status: "disconnected"}
	var updatedAt int64
	err := s.db.QueryRowContext(ctx, `SELECT generation, key_cipher, key_version, key_masked, status, updated_at
		FROM bingyan_bindings WHERE user_id = ?`, userID).
		Scan(&binding.Generation, &binding.Cipher, &binding.KeyVersion, &binding.KeyMasked, &binding.Status, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, nil
	}
	binding.UpdatedAt = time.UnixMilli(updatedAt)
	return binding, err
}

func (s *Store) SaveBingyanBinding(ctx context.Context, binding BingyanBinding, previousGeneration string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	err = tx.QueryRowContext(ctx, "SELECT generation FROM bingyan_bindings WHERE user_id = ?", binding.UserID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if current != previousGeneration {
		return ErrBingyanBindingChanged
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM bingyan_bindings WHERE user_id = ?", binding.UserID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bingyan_bindings
		(user_id, generation, key_cipher, key_version, key_masked, status, updated_at)
		VALUES (?, ?, ?, ?, ?, 'connected', ?)`, binding.UserID, binding.Generation, binding.Cipher,
		binding.KeyVersion, binding.KeyMasked, binding.UpdatedAt.UnixMilli())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteBingyanBinding(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM bingyan_bindings WHERE user_id = ?", userID)
	return err
}

func (s *Store) ExpireBingyanBinding(ctx context.Context, binding BingyanBinding, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Remove the unusable ciphertext and cascade its cache and course index.
	updated, err := tx.ExecContext(ctx, `DELETE FROM bingyan_bindings
		WHERE user_id = ? AND generation = ? AND status = 'connected'`, binding.UserID, binding.Generation)
	if err := requireUpdatedBinding(updated, err); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bingyan_bindings
		(user_id, generation, key_cipher, key_version, key_masked, status, updated_at)
		VALUES (?, ?, X'', ?, ?, 'expired', ?)`, binding.UserID, binding.Generation,
		binding.KeyVersion, binding.KeyMasked, at.UnixMilli())
	if err != nil {
		return err
	}
	return tx.Commit()
}

type BingyanCache struct {
	Payload    []byte
	FetchedAt  time.Time
	FreshUntil time.Time
}

func (s *Store) ReadBingyanCache(ctx context.Context, binding BingyanBinding, key string, now time.Time) (BingyanCache, error) {
	var item BingyanCache
	var fetched, freshUntil int64
	err := s.db.QueryRowContext(ctx, `SELECT c.payload, c.fetched_at, c.fresh_until FROM bingyan_cache c
		JOIN bingyan_bindings b USING (user_id, generation)
		WHERE c.user_id = ? AND c.generation = ? AND c.request_key = ? AND c.stale_until > ? AND b.status = 'connected'`,
		binding.UserID, binding.Generation, key, now.UnixMilli()).Scan(&item.Payload, &fetched, &freshUntil)
	item.FetchedAt, item.FreshUntil = time.UnixMilli(fetched), time.UnixMilli(freshUntil)
	return item, err
}

func (s *Store) SaveBingyanResponse(ctx context.Context, binding BingyanBinding, key string, payload []byte, at time.Time, ttl time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE bingyan_bindings SET updated_at = max(updated_at, ?)
		WHERE user_id = ? AND generation = ? AND status = 'connected'`, at.UnixMilli(), binding.UserID, binding.Generation)
	if err := requireUpdatedBinding(result, err); err != nil {
		return err
	}
	if ttl > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM bingyan_cache
			WHERE user_id = ? AND generation = ? AND stale_until <= ?`, binding.UserID, binding.Generation, at.UnixMilli()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bingyan_cache
			(user_id, generation, request_key, payload, fetched_at, fresh_until, stale_until)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, generation, request_key) DO UPDATE SET payload = excluded.payload,
				fetched_at = excluded.fetched_at, fresh_until = excluded.fresh_until, stale_until = excluded.stale_until
			WHERE excluded.fetched_at >= bingyan_cache.fetched_at`, binding.UserID, binding.Generation, key, payload,
			at.UnixMilli(), at.Add(ttl).UnixMilli(), at.Add(2*ttl).UnixMilli())
		if err != nil {
			return err
		}
		// Bound per-account disk use even when every query string is different.
		_, err = tx.ExecContext(ctx, `DELETE FROM bingyan_cache WHERE user_id = ? AND generation = ?
			AND request_key IN (SELECT request_key FROM bingyan_cache WHERE user_id = ? AND generation = ?
				ORDER BY fetched_at DESC, request_key LIMIT -1 OFFSET 64)`, binding.UserID, binding.Generation,
			binding.UserID, binding.Generation)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) BingyanBackoff(ctx context.Context, binding BingyanBinding, route string, now time.Time) (time.Time, error) {
	var until int64
	err := s.db.QueryRowContext(ctx, `SELECT r.retry_until FROM bingyan_backoffs r
		JOIN bingyan_bindings b USING (user_id, generation)
		WHERE r.user_id = ? AND r.generation = ? AND r.route = ? AND r.retry_until > ? AND b.status = 'connected'`,
		binding.UserID, binding.Generation, route, now.UnixMilli()).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.UnixMilli(until), err
}

func (s *Store) SaveBingyanBackoff(ctx context.Context, binding BingyanBinding, route string, until time.Time) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO bingyan_backoffs (user_id, generation, route, retry_until)
		SELECT user_id, generation, ?, ? FROM bingyan_bindings WHERE user_id = ? AND generation = ? AND status = 'connected'
		ON CONFLICT (user_id, generation, route) DO UPDATE SET retry_until = max(retry_until, excluded.retry_until)`,
		route, until.UnixMilli(), binding.UserID, binding.Generation)
	return requireUpdatedBinding(result, err)
}

func requireUpdatedBinding(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows == 0 {
		return ErrBingyanBindingChanged
	}
	return err
}
