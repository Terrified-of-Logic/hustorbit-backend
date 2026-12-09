package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"time"
)

const (
	maxExtractionAttempts = 3
	extractionLease       = 50 * time.Second
)

type ProfileExtractionJob struct {
	ID                 string
	UserID             int64
	Message            string
	BaseProfileVersion int64
	Attempt            int
}

type ExtractedPreference struct {
	Field string
	Value json.RawMessage
}

func (s *Store) QueueProfileExtraction(ctx context.Context, userID int64, consentVersion int64, sessionID, messageID, message string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO profile_extraction_jobs
		(id, user_id, session_id, message_id, message, base_profile_version, status, available_at)
		SELECT ?, a.user_id, ?, ?, ?, COALESCE(p.version, 0), 'pending', ? FROM ai_consent a
		LEFT JOIN student_profiles p USING (user_id)
		WHERE a.user_id = ? AND a.extract_profile = 1 AND a.version = ?
		ON CONFLICT (user_id, message_id) DO NOTHING`,
		rand.Text(), sessionID, messageID, message, time.Now().UnixMilli(), userID, consentVersion)
	return err
}

// ClaimProfileExtraction atomically claims one eligible job, including an
// expired lease from a previous worker. The attempt number fences old workers.
func (s *Store) ClaimProfileExtraction(ctx context.Context, now time.Time) (ProfileExtractionJob, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE profile_extraction_jobs SET status = 'failed', message = NULL, lease_until = 0
		WHERE status = 'running' AND attempts >= ? AND lease_until <= ?`, maxExtractionAttempts, now.UnixMilli())
	if err != nil {
		return ProfileExtractionJob{}, err
	}
	var job ProfileExtractionJob
	err = s.db.QueryRowContext(ctx, `UPDATE profile_extraction_jobs
		SET status = 'running', attempts = attempts + 1, lease_until = ?
		WHERE id = (SELECT j.id FROM profile_extraction_jobs j JOIN ai_consent a USING (user_id)
			WHERE a.extract_profile = 1 AND j.attempts < ? AND j.available_at <= ?
				AND (j.status = 'pending' OR (j.status = 'running' AND j.lease_until <= ?))
			ORDER BY j.available_at, j.id LIMIT 1)
		RETURNING id, user_id, message, base_profile_version, attempts`,
		now.Add(extractionLease).UnixMilli(), maxExtractionAttempts, now.UnixMilli(), now.UnixMilli()).
		Scan(&job.ID, &job.UserID, &job.Message, &job.BaseProfileVersion, &job.Attempt)
	return job, err
}

func (s *Store) ProfileExtractionActive(ctx context.Context, job ProfileExtractionJob) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM profile_extraction_jobs j JOIN ai_consent a USING (user_id)
		WHERE j.id = ? AND j.user_id = ? AND j.status = 'running' AND j.attempts = ? AND j.lease_until > ?
		AND a.extract_profile = 1)`, job.ID, job.UserID, job.Attempt, time.Now().UnixMilli()).Scan(&active)
	return active, err
}

func (s *Store) FinishProfileExtraction(ctx context.Context, job ProfileExtractionJob, items []ExtractedPreference) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `UPDATE profile_extraction_jobs SET status = 'done', message = NULL, lease_until = 0
		WHERE id = ? AND user_id = ? AND status = 'running' AND attempts = ? AND lease_until > ?
		AND EXISTS (SELECT 1 FROM ai_consent WHERE user_id = ? AND extract_profile = 1)`,
		job.ID, job.UserID, job.Attempt, now, job.UserID)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 0 {
		return err
	}
	profile, err := profileInTx(ctx, tx, job.UserID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, item := range items {
		if profile.FieldMeta[item.Field].Version > job.BaseProfileVersion {
			continue
		}
		updated := profile.ProfilePreferences
		if !updated.applyCandidate(item.Field, item.Value, true) ||
			reflect.DeepEqual(updated.fieldValue(item.Field), profile.ProfilePreferences.fieldValue(item.Field)) {
			continue
		}
		value, err := json.Marshal(updated.fieldValue(item.Field))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_candidates (id, job_id, field, value_json, created_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (job_id, field) DO NOTHING`,
			rand.Text(), job.ID, item.Field, string(value), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) FailProfileExtraction(ctx context.Context, job ProfileExtractionJob, retry bool, now time.Time) error {
	if retry && job.Attempt < maxExtractionAttempts {
		next := now.Add(time.Duration(job.Attempt) * 5 * time.Second)
		_, err := s.db.ExecContext(ctx, `UPDATE profile_extraction_jobs SET status = 'pending', available_at = ?, lease_until = 0
			WHERE id = ? AND status = 'running' AND attempts = ? AND lease_until > ?`,
			next.UnixMilli(), job.ID, job.Attempt, now.UnixMilli())
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE profile_extraction_jobs SET status = 'failed', message = NULL, lease_until = 0
		WHERE id = ? AND status = 'running' AND attempts = ? AND lease_until > ?`, job.ID, job.Attempt, now.UnixMilli())
	return err
}

func (s *Store) CancelSessionExtraction(ctx context.Context, userID int64, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM profile_extraction_jobs WHERE user_id = ? AND session_id = ?`, userID, sessionID)
	return err
}
