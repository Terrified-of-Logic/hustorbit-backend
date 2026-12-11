package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"hustorbit-backend/internal/academic"
)

func (s *Store) ImportAcademic(ctx context.Context, bundle academic.Bundle) error {
	if err := bundle.Validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := writeAcademicBundle(ctx, tx, bundle); err != nil {
		return err
	}
	return tx.Commit()
}

func writeAcademicBundle(ctx context.Context, tx *sql.Tx, bundle academic.Bundle) error {
	for _, item := range bundle.Curricula {
		payload, err := json.Marshal(item)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO academic_curricula
			(id, college, major, enrollment_year, direction, status, payload) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				college = excluded.college, major = excluded.major, enrollment_year = excluded.enrollment_year,
				direction = excluded.direction, status = excluded.status, payload = excluded.payload
			WHERE academic_curricula.payload <> excluded.payload`,
			item.ID, item.College, item.Major, item.EffectiveFrom, item.Direction, item.Status, string(payload))
		if err != nil {
			return fmt.Errorf("import curriculum %q: %w", item.ID, err)
		}
	}
	for _, item := range bundle.Policies {
		payload, err := json.Marshal(item)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO academic_policies
			(id, college, cohort, status, first_academic_years, payload) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				college = excluded.college, cohort = excluded.cohort, status = excluded.status,
				first_academic_years = excluded.first_academic_years, payload = excluded.payload
			WHERE academic_policies.payload <> excluded.payload`,
			item.ID, item.College, item.Cohort, item.Status, item.FirstAcademicYears, string(payload))
		if err != nil {
			return fmt.Errorf("import policy %q: %w", item.ID, err)
		}
	}
	return nil
}

type CurriculumChoice struct {
	academic.CurriculumSummary
	Selected bool `json:"selected"`
}

func (s *Store) Curricula(ctx context.Context, userID int64, college, major string, year int, direction string) ([]CurriculumChoice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.payload, (c.id = COALESCE(s.curriculum_id, ''))
		FROM academic_curricula c
		LEFT JOIN academic_curriculum_selections s ON s.user_id = ?
		WHERE c.status = 'published' AND c.college = ?
			AND (? = '' OR c.major = ?) AND (? = 0 OR c.enrollment_year = ?) AND (? = '' OR c.direction = ?)
		ORDER BY c.enrollment_year DESC, c.major, c.direction, c.id`,
		userID, college, major, major, year, year, direction, direction)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]CurriculumChoice, 0)
	for rows.Next() {
		var item CurriculumChoice
		var data []byte
		if err := rows.Scan(&data, &item.Selected); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &item.CurriculumSummary); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) Curriculum(ctx context.Context, id string) (academic.Curriculum, error) {
	var item academic.Curriculum
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM academic_curricula
		WHERE id = ? AND status IN ('published', 'expired')`, id).Scan(&data)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal(data, &item)
	return item, err
}

func (s *Store) SelectCurriculum(ctx context.Context, userID int64, id string) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO academic_curriculum_selections (user_id, curriculum_id)
		SELECT ?, id FROM academic_curricula WHERE id = ? AND status = 'published'
		ON CONFLICT (user_id) DO UPDATE SET curriculum_id = excluded.curriculum_id`, userID, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) Policies(ctx context.Context, college string, cohort int) ([]academic.Policy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM academic_policies
		WHERE status IN ('published', 'unverified') AND (? = '' OR college = ?) AND (? = 0 OR cohort = ?)
		ORDER BY cohort DESC, id`, college, college, cohort, cohort)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]academic.Policy, 0)
	for rows.Next() {
		var item academic.Policy
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ApplicablePolicy prefers the requested year's published policy. An earlier
// policy is eligible only during the reference period recorded with its source.
func (s *Store) ApplicablePolicy(ctx context.Context, college string, cohort int) (*academic.Policy, error) {
	if college == "" || cohort == 0 {
		return nil, nil
	}
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM academic_policies
		WHERE college = ? AND status = 'published' AND
			(cohort = ? OR (cohort < ? AND json_extract(payload, '$.referenceThrough') >= ?))
		ORDER BY cohort DESC, id LIMIT 1`, college, cohort, cohort, cohort).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var policy academic.Policy
	if err := json.Unmarshal(data, &policy); err != nil {
		return nil, err
	}
	return &policy, nil
}

func (s *Store) GeneralPolicy(ctx context.Context) (academic.Policy, error) {
	var item academic.Policy
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM academic_policies WHERE id = 'general'").Scan(&data)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal(data, &item)
	return item, err
}

// PublicCurricula returns the complete published versions for a college.
func (s *Store) PublicCurricula(ctx context.Context, college string) ([]academic.Curriculum, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM academic_curricula
		WHERE college = ? AND status = 'published' ORDER BY enrollment_year DESC, major, direction, id`, college)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]academic.Curriculum, 0)
	for rows.Next() {
		var item academic.Curriculum
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type CollegeDirectoryEntry struct {
	Name   string   `json:"name"`
	Majors []string `json:"majors"`
}

func (s *Store) CollegeDirectory(ctx context.Context) ([]CollegeDirectoryEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT college,major FROM academic_curricula
		WHERE status='published' ORDER BY college,major`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CollegeDirectoryEntry{}
	for rows.Next() {
		var college, major string
		if err := rows.Scan(&college, &major); err != nil {
			return nil, err
		}
		if len(items) == 0 || items[len(items)-1].Name != college {
			items = append(items, CollegeDirectoryEntry{Name: college})
		}
		last := &items[len(items)-1]
		last.Majors = append(last.Majors, major)
	}
	return items, rows.Err()
}
