package store

import (
	"context"
	"database/sql"
	"errors"
)

type AIConsent struct {
	ShareProfile     bool `json:"shareProfile"`
	ShareCourses     bool `json:"shareCourses"`
	ShareGrades      bool `json:"shareGrades"`
	ShareSchedule    bool `json:"shareSchedule"`
	ExtractProfile   bool `json:"extractProfile"`
	AutoApplyProfile bool `json:"autoApplyProfile"`
}

type AISettings struct {
	Consent         AIConsent
	Personalization bool
	Version         int64
}

const aiSettingsColumns = `share_profile, share_courses, share_grades, share_schedule, personalization, version, extract_profile, auto_apply_profile`

func (s *Store) AISettings(ctx context.Context, userID int64) (AISettings, error) {
	settings, err := scanAISettings(s.db.QueryRowContext(ctx,
		`SELECT `+aiSettingsColumns+` FROM ai_consent WHERE user_id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return AISettings{Personalization: true}, nil
	}
	return settings, err
}

func (s *Store) SaveAISettings(ctx context.Context, userID int64, consent AIConsent, personalization, extractProfile, autoApplyProfile *bool) (AISettings, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AISettings{}, err
	}
	defer tx.Rollback()
	settings, err := scanAISettings(tx.QueryRowContext(ctx, `INSERT INTO ai_consent
		(user_id, `+aiSettingsColumns+`) VALUES (?1, ?2, ?3, ?4, ?5, COALESCE(?6, 1), 1, COALESCE(?7, 1), COALESCE(?8, 1))
		ON CONFLICT (user_id) DO UPDATE SET
			share_profile = excluded.share_profile, share_courses = excluded.share_courses,
			share_grades = excluded.share_grades, share_schedule = excluded.share_schedule,
			personalization = COALESCE(?6, ai_consent.personalization),
			extract_profile = COALESCE(?7, ai_consent.extract_profile),
			auto_apply_profile = COALESCE(?8, ai_consent.auto_apply_profile),
			version = ai_consent.version + (ai_consent.share_profile <> ?2 OR ai_consent.share_courses <> ?3
				OR ai_consent.share_grades <> ?4 OR ai_consent.share_schedule <> ?5
				OR ai_consent.personalization <> COALESCE(?6, ai_consent.personalization)
				OR ai_consent.extract_profile <> COALESCE(?7, ai_consent.extract_profile)
				OR ai_consent.auto_apply_profile <> COALESCE(?8, ai_consent.auto_apply_profile))
		RETURNING `+aiSettingsColumns, userID, consent.ShareProfile, consent.ShareCourses,
		consent.ShareGrades, consent.ShareSchedule, personalization, extractProfile, autoApplyProfile))
	if err != nil {
		return AISettings{}, err
	}
	if extractProfile != nil && !*extractProfile {
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_extraction_jobs WHERE user_id = ?`, userID); err != nil {
			return AISettings{}, err
		}
	}
	return settings, tx.Commit()
}

func scanAISettings(row *sql.Row) (AISettings, error) {
	var settings AISettings
	err := row.Scan(&settings.Consent.ShareProfile, &settings.Consent.ShareCourses,
		&settings.Consent.ShareGrades, &settings.Consent.ShareSchedule, &settings.Personalization, &settings.Version,
		&settings.Consent.ExtractProfile, &settings.Consent.AutoApplyProfile)
	return settings, err
}

func (s *Store) SetPersonalization(ctx context.Context, userID int64, enabled bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ai_consent
		(user_id, share_profile, share_courses, share_grades, share_schedule, personalization, version, extract_profile, auto_apply_profile)
		VALUES (?, 1, 0, 0, 0, ?, 1, 1, 1)
		ON CONFLICT (user_id) DO UPDATE SET
			version = ai_consent.version + (ai_consent.personalization <> excluded.personalization),
			personalization = excluded.personalization`, userID, enabled)
	return err
}
