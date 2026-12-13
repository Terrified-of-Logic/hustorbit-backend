package store

import (
	"context"
	"strings"
)

// CourseDismissals returns the course keys the user removed from their course
// lists. Keys are opaque: they may be backend course ids ("by-…:term:status"),
// grade ids, manual course ids or curriculum-inferred ids.
func (s *Store) CourseDismissals(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT course_key FROM course_dismissals WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make([]string, 0)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// DismissCourse hides one course row for the user without touching the
// underlying Bingyan or grade records.
func (s *Store) DismissCourse(ctx context.Context, userID int64, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 {
		return ErrInvalidCourseKey
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO course_dismissals (user_id, course_key) VALUES (?, ?)
		ON CONFLICT (user_id, course_key) DO NOTHING`, userID, key)
	return err
}

// RestoreCourse brings a dismissed course row back.
func (s *Store) RestoreCourse(ctx context.Context, userID int64, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM course_dismissals WHERE user_id = ? AND course_key = ?`, userID, strings.TrimSpace(key))
	return err
}
