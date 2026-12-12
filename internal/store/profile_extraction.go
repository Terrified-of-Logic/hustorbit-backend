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
	SessionID          string
	MessageID          string
	BaseProfileVersion int64
	Attempt            int
}

// ExtractedPreference is one field change the model read from a message.
// Delta is the value the message names: the items to add or remove, or the
// whole new value for a set. WeekStart is set by the server for a week-scoped
// candidate; the model never supplies it.
type ExtractedPreference struct {
	Field     string
	Op        string
	Scope     string
	WeekStart string
	Delta     json.RawMessage
}

// ExtractedClarification is a statement the model could not attribute to one
// field. It is surfaced as a question rather than turned into a guess.
type ExtractedClarification struct {
	Question string
	Fields   []string
}

// beijingWeekStart is the Monday of the week containing now, in Beijing time.
func beijingWeekStart(now time.Time) string {
	day := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	// time.Weekday counts Sunday as 0; ISO weeks start on Monday.
	offset := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -offset).Format(time.DateOnly)
}

// isWeekStart reports whether value is a Monday in YYYY-MM-DD form.
func isWeekStart(value string) bool {
	day, err := time.Parse(time.DateOnly, value)
	return err == nil && day.Weekday() == time.Monday
}

func (s *Store) QueueProfileExtraction(ctx context.Context, userID int64, consentVersion int64, sessionID, messageID, message string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO profile_extraction_jobs
		(id, user_id, session_id, message_id, message, base_profile_version, status, available_at, auto_apply_profile)
		SELECT ?, a.user_id, ?, ?, ?, COALESCE(p.version, 0), 'pending', ?, a.auto_apply_profile FROM ai_consent a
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
		RETURNING id, user_id, message, base_profile_version, attempts, session_id, message_id`,
		now.Add(extractionLease).UnixMilli(), maxExtractionAttempts, now.UnixMilli(), now.UnixMilli()).
		Scan(&job.ID, &job.UserID, &job.Message, &job.BaseProfileVersion, &job.Attempt, &job.SessionID, &job.MessageID)
	return job, err
}

// ProfileExtractionHistory returns earlier turns from the same session and consent version.
func (s *Store) ProfileExtractionHistory(ctx context.Context, job ProfileExtractionJob, limit int) ([]AIChatTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT older.message_id, older.question, older.reply, '[]', older.created_at
		FROM ai_chat_turns AS current
		JOIN ai_consent AS consent ON consent.user_id = current.user_id
			AND consent.version = current.consent_version AND consent.extract_profile = 1
		JOIN ai_chat_turns AS older ON older.user_id = current.user_id AND older.session_id = current.session_id
			AND older.consent_version = current.consent_version AND older.seq < current.seq
		WHERE current.user_id = ? AND current.session_id = ? AND current.message_id = ?
		ORDER BY older.seq DESC LIMIT ?`, job.UserID, job.SessionID, job.MessageID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAIChatTurns(rows)
}

func (s *Store) ProfileExtractionActive(ctx context.Context, job ProfileExtractionJob) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM profile_extraction_jobs j JOIN ai_consent a USING (user_id)
		WHERE j.id = ? AND j.user_id = ? AND j.status = 'running' AND j.attempts = ? AND j.lease_until > ?
		AND a.extract_profile = 1)`, job.ID, job.UserID, job.Attempt, time.Now().UnixMilli()).Scan(&active)
	return active, err
}

// FinishProfileExtraction applies unambiguous inferred preferences and keeps
// changes to explicitly set fields, temporary hours, and questions for review.
func (s *Store) FinishProfileExtraction(ctx context.Context, job ProfileExtractionJob, items []ExtractedPreference,
	clarifications []ExtractedClarification) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	finishedAt := time.Now()
	now := finishedAt.UnixMilli()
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
	var automatic bool
	if err := tx.QueryRowContext(ctx, `SELECT j.auto_apply_profile AND a.auto_apply_profile
		FROM profile_extraction_jobs j JOIN ai_consent a USING (user_id) WHERE j.id = ?`, job.ID).Scan(&automatic); err != nil {
		return err
	}
	reviewFields := fieldsRequiringReview(items, clarifications)
	resolved := make(map[string]bool)
	changed := false
	for _, item := range items {
		if item.Scope == ScopeWeek {
			// A one-week override is independent of the long-term field, so a
			// newer weekly_hours edit neither blocks nor invalidates it.
			item.WeekStart = beijingWeekStart(time.Now())
			if _, ok := profile.ProfilePreferences.applyOp(item.Field, item.Op, item.Delta); ok {
				resolved[item.Field] = true
			}
			if err := saveWeekCandidate(ctx, tx, job, item, profile, now); err != nil {
				return err
			}
			continue
		}
		if profile.FieldMeta[item.Field].Version > job.BaseProfileVersion {
			continue
		}
		previous := profile.ProfilePreferences.fieldValue(item.Field)
		updated, ok := profile.ProfilePreferences.applyOp(item.Field, item.Op, item.Delta)
		if !ok {
			continue
		}
		resolved[item.Field] = true
		if reflect.DeepEqual(updated.fieldValue(item.Field), previous) {
			continue
		}
		if automatic && profile.TargetRecommendationYear != nil && !reviewFields[item.Field] &&
			canUpdateAutomatically(profile.FieldMeta[item.Field], previous) {
			if profile.FieldMeta == nil {
				profile.FieldMeta = make(map[string]ProfileFieldMeta)
			}
			profile.ProfilePreferences = updated
			profile.FieldMeta[item.Field] = ProfileFieldMeta{Source: "ai", Automatic: true, ConfirmedAt: finishedAt, Version: profile.Version + 1}
			changed = true
			continue
		}
		value, err := json.Marshal(updated.fieldValue(item.Field))
		if err != nil {
			return err
		}
		if err := saveCandidate(ctx, tx, job, item, value, previous, nil, now); err != nil {
			return err
		}
	}
	if changed {
		if _, err := saveProfilePreferences(ctx, tx, job.UserID, profile, finishedAt); err != nil {
			return err
		}
	}
	for _, clarification := range clarifications {
		for _, field := range clarification.Fields {
			resolved[field] = true
		}
	}
	for field := range resolved {
		// A new answer or a more recent clarification supersedes older questions
		// about that field in the same conversation.
		if _, err := tx.ExecContext(ctx, `UPDATE profile_clarifications AS q SET resolved_at = ?
			WHERE q.resolved_at IS NULL AND json_array_length(q.fields) = 1 AND json_extract(q.fields, '$[0]') = ?
			AND EXISTS (
				SELECT 1 FROM profile_extraction_jobs AS older_job
				JOIN ai_chat_turns AS older ON older.user_id = older_job.user_id AND older.session_id = older_job.session_id AND older.message_id = older_job.message_id
				JOIN ai_chat_turns AS current ON current.user_id = older.user_id AND current.session_id = older.session_id AND current.seq > older.seq
				WHERE older_job.id = q.job_id AND current.user_id = ? AND current.session_id = ? AND current.message_id = ?
			)`, now, field, job.UserID, job.SessionID, job.MessageID); err != nil {
			return err
		}
	}
	for _, clarification := range clarifications {
		fields, err := json.Marshal(clarification.Fields)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_clarifications (id, job_id, question, fields, created_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (job_id, question) DO NOTHING`,
			rand.Text(), job.ID, clarification.Question, string(fields), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func fieldsRequiringReview(items []ExtractedPreference, clarifications []ExtractedClarification) map[string]bool {
	review := make(map[string]bool)
	seen := make(map[string]bool)
	for _, item := range items {
		if item.Scope == ScopeWeek {
			continue
		}
		if seen[item.Field] {
			review[item.Field] = true
		}
		seen[item.Field] = true
	}
	for _, clarification := range clarifications {
		for _, field := range clarification.Fields {
			review[field] = true
		}
	}
	return review
}

func canUpdateAutomatically(meta ProfileFieldMeta, previous any) bool {
	if meta.Source != "" {
		return meta.Automatic
	}
	// Older profiles can have saved preferences without field metadata.
	switch value := previous.(type) {
	case nil:
		return true
	case []string:
		return len(value) == 0
	case *float64:
		return value == nil
	case *bool:
		return value == nil
	case string:
		return value == ""
	default:
		return false
	}
}

// saveWeekCandidate stores a one-week hours override. It compares against the
// hours already recorded for that week, never against the long-term profile.
func saveWeekCandidate(ctx context.Context, tx *sql.Tx, job ProfileExtractionJob, item ExtractedPreference,
	profile Profile, now int64) error {
	if item.Field != "weeklyHours" || item.Op != OpSet || !isWeekStart(item.WeekStart) {
		return nil
	}
	var hours float64
	if json.Unmarshal(item.Delta, &hours) != nil || hours < 0 || hours > 60 {
		return nil
	}
	var current sql.NullFloat64
	err := tx.QueryRowContext(ctx, `SELECT hours FROM profile_week_hours WHERE user_id = ? AND week_start = ?`,
		job.UserID, item.WeekStart).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var previous any
	if current.Valid {
		previous = current.Float64
	} else if profile.WeeklyHours != nil {
		previous = *profile.WeeklyHours
	}
	if previous != nil && previous == hours {
		return nil
	}
	return saveCandidate(ctx, tx, job, item, item.Delta, previous, &item.WeekStart, now)
}

func saveCandidate(ctx context.Context, tx *sql.Tx, job ProfileExtractionJob, item ExtractedPreference,
	value json.RawMessage, previous any, weekStart *string, now int64) error {
	previousJSON, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	op := item.Op
	if op == "" {
		op = OpSet
	}
	scope := item.Scope
	if scope == "" {
		scope = ScopeProfile
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO profile_candidates
		(id, job_id, field, op, scope, value_json, delta_json, previous_json, week_start, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (job_id, field, scope) DO NOTHING`,
		rand.Text(), job.ID, item.Field, op, scope, string(value), string(item.Delta), string(previousJSON), weekStart, now)
	return err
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
