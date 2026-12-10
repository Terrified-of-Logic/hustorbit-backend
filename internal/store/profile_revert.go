package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"
)

var ErrNoProfileRevision = errors.New("no earlier distinct profile field value")

func IsRevertibleProfileField(field string) bool {
	return field == "competitionExperience" || slices.Contains(candidateFields[:], field)
}

func (s *Store) RevertProfilePreference(ctx context.Context, userID int64, field string) (Profile, any, any, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, nil, nil, err
	}
	defer tx.Rollback()
	profile, err := profileInTx(ctx, tx, userID)
	if err != nil {
		return Profile{}, nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT json_extract(snapshot, '$.preferences') FROM student_profile_revisions
		WHERE user_id = ? ORDER BY version DESC`, userID)
	if err != nil {
		return Profile{}, nil, nil, err
	}
	defer rows.Close()

	previous := preferenceValue(profile.ProfilePreferences, field)
	var restored ProfilePreferences
	found := false
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return Profile{}, nil, nil, err
		}
		restored = ProfilePreferences{}
		if err := json.Unmarshal(raw, &restored); err != nil {
			return Profile{}, nil, nil, err
		}
		if !reflect.DeepEqual(preferenceValue(restored, field), previous) {
			found = true
			break
		}
	}
	if err := rows.Err(); err != nil {
		return Profile{}, nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return Profile{}, nil, nil, err
	}
	if !found {
		return Profile{}, nil, nil, ErrNoProfileRevision
	}

	prefs := &profile.ProfilePreferences
	switch field {
	case "interests":
		prefs.Interests = restored.Interests
	case "competitionExperience":
		prefs.CompetitionExperience = restored.CompetitionExperience
	case "weeklyHours":
		prefs.WeeklyHours = restored.WeeklyHours
	case "teamPreference":
		prefs.TeamPreference = restored.TeamPreference
	case "improveCourses":
		prefs.TargetCourses = restored.TargetCourses
	case "target":
		prefs.WeightedScoreGoal = restored.WeightedScoreGoal
	case "recommendationIntent":
		prefs.WantsPostgraduateRecommendation = restored.WantsPostgraduateRecommendation
	default:
		return Profile{}, nil, nil, ErrNoProfileRevision
	}

	updated, err := updateProfilePreferences(ctx, tx, userID, profile, field, "user")
	if err != nil {
		return Profile{}, nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, nil, nil, err
	}
	return updated, preferenceValue(updated.ProfilePreferences, field), previous, nil
}

func preferenceValue(p ProfilePreferences, field string) any {
	if field == "competitionExperience" {
		return p.CompetitionExperience
	}
	return p.fieldValue(field)
}

func updateProfilePreferences(ctx context.Context, tx *sql.Tx, userID int64, profile Profile, field, source string) (Profile, error) {
	if profile.FieldMeta == nil {
		profile.FieldMeta = make(map[string]ProfileFieldMeta)
	}
	now := time.Now()
	profile.FieldMeta[field] = ProfileFieldMeta{Source: source, ConfirmedAt: now, Version: profile.Version + 1}
	return saveProfilePreferences(ctx, tx, userID, profile, now)
}

func saveProfilePreferences(ctx context.Context, tx *sql.Tx, userID int64, profile Profile, now time.Time) (Profile, error) {
	preferences, err := json.Marshal(profile.ProfilePreferences)
	if err != nil {
		return Profile{}, err
	}
	meta, err := json.Marshal(profile.FieldMeta)
	if err != nil {
		return Profile{}, err
	}
	return scanProfile(tx.QueryRowContext(ctx, `UPDATE student_profiles
		SET preferences_json = ?, field_meta_json = ?, version = version + 1, updated_at = ? WHERE user_id = ?
		RETURNING `+profileColumns, string(preferences), string(meta), now.UnixMilli(), userID))
}
