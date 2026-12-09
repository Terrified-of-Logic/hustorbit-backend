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
)

type ProfileCandidate struct {
	ID                 string          `json:"id"`
	Field              string          `json:"field"`
	Value              json.RawMessage `json:"value"`
	Source             string          `json:"source"`
	CreatedAt          time.Time       `json:"createdAt"`
	SourceMessageID    string          `json:"sourceMessageId"`
	BaseProfileVersion int64           `json:"baseProfileVersion"`
}

func (s *Store) ProfileCandidates(ctx context.Context, userID int64) ([]ProfileCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.field, c.value_json, c.created_at, j.message_id, j.base_profile_version
		FROM profile_candidates c JOIN profile_extraction_jobs j ON j.id = c.job_id JOIN ai_consent a USING (user_id)
		WHERE j.user_id = ? AND c.status = 'pending' AND a.extract_profile = 1 ORDER BY c.created_at DESC, c.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ProfileCandidate{}
	for rows.Next() {
		var item ProfileCandidate
		var value string
		var createdAt int64
		if err := rows.Scan(&item.ID, &item.Field, &value, &createdAt, &item.SourceMessageID, &item.BaseProfileVersion); err != nil {
			return nil, err
		}
		item.Source = "ai"
		item.Value = json.RawMessage(value)
		item.CreatedAt = time.UnixMilli(createdAt).UTC()
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) AcceptProfileCandidate(ctx context.Context, userID int64, id string) (Profile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	var field, value, status string
	var baseVersion int64
	err = tx.QueryRowContext(ctx, `SELECT c.field, c.value_json, c.status, j.base_profile_version
		FROM profile_candidates c JOIN profile_extraction_jobs j ON j.id = c.job_id JOIN ai_consent a USING (user_id)
		WHERE c.id = ? AND j.user_id = ? AND a.extract_profile = 1`, id, userID).
		Scan(&field, &value, &status, &baseVersion)
	if err != nil {
		return Profile{}, err
	}
	profile, err := profileInTx(ctx, tx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrProfileRequired
	}
	if err != nil {
		return Profile{}, err
	}
	if profile.TargetRecommendationYear == nil {
		return Profile{}, ErrProfileRequired
	}
	if status == "accepted" {
		return profile, nil
	}
	if profile.FieldMeta[field].Version > baseVersion {
		return Profile{}, ErrCandidateConflict
	}
	if !profile.ProfilePreferences.applyCandidate(field, json.RawMessage(value), false) {
		return Profile{}, ErrCandidateConflict
	}
	if profile.FieldMeta == nil {
		profile.FieldMeta = make(map[string]ProfileFieldMeta)
	}
	now := time.Now()
	profile.FieldMeta[field] = ProfileFieldMeta{Source: "ai", ConfirmedAt: now, Version: profile.Version + 1}
	preferences, err := json.Marshal(profile.ProfilePreferences)
	if err != nil {
		return Profile{}, err
	}
	meta, err := json.Marshal(profile.FieldMeta)
	if err != nil {
		return Profile{}, err
	}
	profile, err = scanProfile(tx.QueryRowContext(ctx, `UPDATE student_profiles
		SET preferences_json = ?, field_meta_json = ?, version = version + 1, updated_at = ? WHERE user_id = ?
		RETURNING `+profileColumns, string(preferences), string(meta), now.UnixMilli(), userID))
	if err != nil {
		return Profile{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile_candidates SET status = 'accepted' WHERE id = ?`, id); err != nil {
		return Profile{}, err
	}
	return profile, tx.Commit()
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
