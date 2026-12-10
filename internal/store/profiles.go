package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"time"
)

type ProfilePreferences struct {
	Interests                       []string `json:"interests"`
	CompetitionExperience           string   `json:"competition_experience,omitempty"`
	WeeklyHours                     *float64 `json:"weekly_hours,omitempty"`
	TeamPreference                  string   `json:"team_preference,omitempty"`
	TargetCourses                   []string `json:"target_courses"`
	WeightedScoreGoal               *float64 `json:"weighted_score_goal,omitempty"`
	WantsPostgraduateRecommendation *bool    `json:"wants_postgraduate_recommendation,omitempty"`
}

var ErrProfileChanged = errors.New("profile version has changed")

type ProfileInput struct {
	Department               string `json:"department"`
	Major                    string `json:"major"`
	EntryYear                int    `json:"entry_year"`
	GradeOverride            *int   `json:"grade_override,omitempty"`
	TargetRecommendationYear *int   `json:"target_recommendation_year,omitempty"`
	ExpectedVersion          *int64 `json:"-"`
	ProfilePreferences
}

type Profile struct {
	ProfileInput
	Version   int64                       `json:"version"`
	UpdatedAt time.Time                   `json:"updated_at"`
	FieldMeta map[string]ProfileFieldMeta `json:"-"`
}

type ProfileFieldMeta struct {
	Source      string    `json:"source"`
	ConfirmedAt time.Time `json:"confirmedAt"`
	Version     int64     `json:"version"`
	Automatic   bool      `json:"automatic,omitempty"`
}

const profileColumns = `department, major, entry_year, grade_override, target_recommendation_year,
	preferences_json, version, updated_at, field_meta_json`

func (s *Store) Profile(ctx context.Context, userID int64) (Profile, error) {
	return scanProfile(s.db.QueryRowContext(ctx,
		"SELECT "+profileColumns+" FROM student_profiles WHERE user_id = ?", userID))
}

// ProfileAfter supplies a profile only when a background update made it newer.
func (s *Store) ProfileAfter(ctx context.Context, userID, version int64) (Profile, error) {
	return scanProfile(s.db.QueryRowContext(ctx,
		"SELECT "+profileColumns+" FROM student_profiles WHERE user_id = ? AND version > ?", userID, version))
}

func (s *Store) SaveProfile(ctx context.Context, userID int64, input ProfileInput) (Profile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	previous, err := profileInTx(ctx, tx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Profile{}, err
	}
	if input.ExpectedVersion != nil && previous.Version != *input.ExpectedVersion {
		return Profile{}, ErrProfileChanged
	}
	if previous.FieldMeta == nil {
		previous.FieldMeta = make(map[string]ProfileFieldMeta)
	}
	now := time.Now()
	for _, field := range candidateFields {
		if !reflect.DeepEqual(previous.ProfilePreferences.fieldValue(field), input.ProfilePreferences.fieldValue(field)) {
			previous.FieldMeta[field] = ProfileFieldMeta{Source: "user", ConfirmedAt: now, Version: previous.Version + 1}
		}
	}
	preferences, err := json.Marshal(input.ProfilePreferences)
	if err != nil {
		return Profile{}, err
	}
	meta, err := json.Marshal(previous.FieldMeta)
	if err != nil {
		return Profile{}, err
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO student_profiles
		(user_id, department, major, entry_year, grade_override, target_recommendation_year, preferences_json, updated_at, field_meta_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET
			department = excluded.department,
			major = excluded.major,
			entry_year = excluded.entry_year,
			grade_override = excluded.grade_override,
			target_recommendation_year = excluded.target_recommendation_year,
			preferences_json = excluded.preferences_json,
			field_meta_json = excluded.field_meta_json,
			version = student_profiles.version + 1,
			updated_at = excluded.updated_at
		RETURNING `+profileColumns,
		userID, input.Department, input.Major, input.EntryYear, input.GradeOverride,
		input.TargetRecommendationYear, string(preferences), now.UnixMilli(), string(meta))
	profile, err := scanProfile(row)
	if err != nil {
		return Profile{}, err
	}
	return profile, tx.Commit()
}

func profileInTx(ctx context.Context, tx *sql.Tx, userID int64) (Profile, error) {
	return scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM student_profiles WHERE user_id = ?", userID))
}

func scanProfile(row interface{ Scan(...any) error }) (Profile, error) {
	var profile Profile
	var preferences, meta string
	var updatedAt int64
	if err := row.Scan(&profile.Department, &profile.Major, &profile.EntryYear, &profile.GradeOverride,
		&profile.TargetRecommendationYear, &preferences, &profile.Version, &updatedAt, &meta); err != nil {
		return Profile{}, err
	}
	if err := json.Unmarshal([]byte(preferences), &profile.ProfilePreferences); err != nil {
		return Profile{}, err
	}
	if err := json.Unmarshal([]byte(meta), &profile.FieldMeta); err != nil {
		return Profile{}, err
	}
	profile.UpdatedAt = time.UnixMilli(updatedAt).UTC()
	return profile, nil
}
