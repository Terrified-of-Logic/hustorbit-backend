package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrCandidateConflict = errors.New("profile field changed after extraction was queued")
	ErrProfileRequired   = errors.New("complete the profile before accepting a candidate")
	ErrWeekStart         = errors.New("week-scoped candidate needs a Monday week start")
)

// ProfileCandidate is one reviewable change to the profile. Delta is what the
// message named, Value is what the profile becomes, Previous is what it was.
type ProfileCandidate struct {
	ID                 string          `json:"id"`
	Field              string          `json:"field"`
	Op                 string          `json:"op"`
	Scope              string          `json:"scope"`
	WeekStart          *string         `json:"weekStart,omitempty"`
	Value              json.RawMessage `json:"value"`
	Delta              json.RawMessage `json:"delta"`
	Previous           json.RawMessage `json:"previous"`
	Source             string          `json:"source"`
	CreatedAt          time.Time       `json:"createdAt"`
	SourceMessageID    string          `json:"sourceMessageId"`
	BaseProfileVersion int64           `json:"baseProfileVersion"`
	status             string
}

// ProfileClarification is a statement the extractor could not attribute to one
// field. It carries the question to ask and the fields it might refer to.
type ProfileClarification struct {
	ID              string    `json:"id"`
	Question        string    `json:"question"`
	Fields          []string  `json:"fields"`
	SourceMessageID string    `json:"sourceMessageId"`
	CreatedAt       time.Time `json:"createdAt"`
}

const candidateColumns = `c.id, c.field, c.op, c.scope, c.week_start, c.value_json, c.delta_json, c.previous_json,
	c.created_at, j.message_id, j.base_profile_version, c.status`

func (s *Store) ProfileCandidates(ctx context.Context, userID int64) ([]ProfileCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+candidateColumns+`
		FROM profile_candidates c JOIN profile_extraction_jobs j ON j.id = c.job_id JOIN ai_consent a USING (user_id)
		WHERE j.user_id = ? AND c.status = 'pending' AND a.extract_profile = 1 ORDER BY c.created_at DESC, c.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProfileCandidate{}
	for rows.Next() {
		item, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func scanCandidate(row interface{ Scan(...any) error }) (ProfileCandidate, error) {
	var item ProfileCandidate
	var value, delta, previous string
	var weekStart sql.NullString
	var createdAt int64
	if err := row.Scan(&item.ID, &item.Field, &item.Op, &item.Scope, &weekStart, &value, &delta, &previous,
		&createdAt, &item.SourceMessageID, &item.BaseProfileVersion, &item.status); err != nil {
		return ProfileCandidate{}, err
	}
	item.Source = "ai"
	item.Value, item.Delta, item.Previous = json.RawMessage(value), json.RawMessage(delta), json.RawMessage(previous)
	if weekStart.Valid {
		item.WeekStart = &weekStart.String
	}
	item.CreatedAt = time.UnixMilli(createdAt).UTC()
	return item, nil
}

// ProfileClarifications lists the open questions raised by the extractor.
func (s *Store) ProfileClarifications(ctx context.Context, userID int64) ([]ProfileClarification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT q.id, q.question, q.fields, q.created_at, j.message_id
		FROM profile_clarifications q JOIN profile_extraction_jobs j ON j.id = q.job_id JOIN ai_consent a USING (user_id)
		WHERE j.user_id = ? AND a.extract_profile = 1 AND q.resolved_at IS NULL AND json_array_length(q.fields) = 1
		ORDER BY q.created_at DESC, q.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProfileClarification{}
	for rows.Next() {
		var item ProfileClarification
		var fields string
		var createdAt int64
		if err := rows.Scan(&item.ID, &item.Question, &fields, &createdAt, &item.SourceMessageID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(fields), &item.Fields); err != nil {
			return nil, err
		}
		item.CreatedAt = time.UnixMilli(createdAt).UTC()
		items = append(items, item)
	}
	return items, rows.Err()
}

// DismissProfileClarification removes one answered question.
func (s *Store) DismissProfileClarification(ctx context.Context, userID int64, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM profile_clarifications WHERE id = ?
		AND job_id IN (SELECT id FROM profile_extraction_jobs WHERE user_id = ?)`, id, userID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}

// EffectiveWeeklyHours returns the hours to plan with for the current week:
// the one-week override when the student set one, otherwise the long-term
// preference.
func (s *Store) EffectiveWeeklyHours(ctx context.Context, userID int64, now time.Time) (*float64, error) {
	profile, err := s.Profile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hours float64
	err = s.db.QueryRowContext(ctx, `SELECT hours FROM profile_week_hours WHERE user_id = ? AND week_start = ?`,
		userID, beijingWeekStart(now)).Scan(&hours)
	if errors.Is(err, sql.ErrNoRows) {
		return profile.WeeklyHours, nil
	}
	if err != nil {
		return nil, err
	}
	return &hours, nil
}

// AcceptProfileCandidate applies one candidate. A week-scoped candidate only
// records hours for its week; a profile candidate replaces the field with the
// reviewed value and keeps the field version check.
func (s *Store) AcceptProfileCandidate(ctx context.Context, userID int64, id string) (Profile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	candidate, err := candidateInTx(ctx, tx, userID, id)
	if err != nil {
		return Profile{}, err
	}
	profile, err := profileInTx(ctx, tx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Profile{}, err
	}
	if candidate.status == "accepted" {
		return profile, nil
	}
	if candidate.Scope == ScopeWeek {
		// A one-week override never touches the long-term field, so it neither
		// needs a saved profile nor conflicts with a newer weekly_hours edit.
		if candidate.WeekStart == nil || !isWeekStart(*candidate.WeekStart) {
			return Profile{}, ErrWeekStart
		}
		var hours float64
		if json.Unmarshal(candidate.Value, &hours) != nil || hours < 0 || hours > 60 {
			return Profile{}, ErrCandidateConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_week_hours (user_id, week_start, hours, source, updated_at)
			VALUES (?, ?, ?, 'ai', ?) ON CONFLICT (user_id, week_start) DO UPDATE SET
				hours = excluded.hours, source = excluded.source, updated_at = excluded.updated_at`,
			userID, *candidate.WeekStart, hours, time.Now().UnixMilli()); err != nil {
			return Profile{}, err
		}
	} else {
		if errors.Is(err, sql.ErrNoRows) || profile.TargetRecommendationYear == nil {
			return Profile{}, ErrProfileRequired
		}
		if profile.FieldMeta[candidate.Field].Version > candidate.BaseProfileVersion {
			return Profile{}, ErrCandidateConflict
		}
		if !profile.ProfilePreferences.applySet(candidate.Field, candidate.Value) {
			return Profile{}, ErrCandidateConflict
		}
		if profile, err = updateProfilePreferences(ctx, tx, userID, profile, candidate.Field, "ai"); err != nil {
			return Profile{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile_candidates SET status = 'accepted' WHERE id = ?`, id); err != nil {
		return Profile{}, err
	}
	return profile, tx.Commit()
}

func candidateInTx(ctx context.Context, tx *sql.Tx, userID int64, id string) (ProfileCandidate, error) {
	return scanCandidate(tx.QueryRowContext(ctx, `SELECT `+candidateColumns+`
		FROM profile_candidates c JOIN profile_extraction_jobs j ON j.id = c.job_id JOIN ai_consent a USING (user_id)
		WHERE c.id = ? AND j.user_id = ? AND a.extract_profile = 1`, id, userID))
}

func (s *Store) RejectProfileCandidate(ctx context.Context, userID int64, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM profile_candidates
		WHERE id = ? AND status = 'pending' AND job_id IN (SELECT id FROM profile_extraction_jobs WHERE user_id = ?)`, id, userID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}
