package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"hustorbit-backend/internal/academic"
)

type CourseRef struct {
	ID      string
	Name    string
	Teacher string
	Term    string
}

func (s *Store) SaveBingyanCourses(ctx context.Context, binding BingyanBinding, courses []CourseRef) error {
	if len(courses) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM bingyan_bindings
		WHERE user_id = ? AND generation = ? AND status = 'connected')`,
		binding.UserID, binding.Generation).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return ErrBingyanBindingChanged
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO bingyan_course_refs
		(user_id, generation, course_id, name, teacher, term) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, generation, course_id, term) DO NOTHING`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, course := range courses {
		if _, err := stmt.ExecContext(ctx, binding.UserID, binding.Generation, course.ID,
			course.Name, course.Teacher, course.Term); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) BingyanCourses(ctx context.Context, binding BingyanBinding) ([]CourseRef, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.course_id, c.name, c.teacher, c.term
		FROM bingyan_course_refs c JOIN bingyan_bindings b USING (user_id, generation)
		WHERE c.user_id = ? AND c.generation = ? AND b.status = 'connected'
		ORDER BY c.course_id, c.term DESC`, binding.UserID, binding.Generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var courses []CourseRef
	for rows.Next() {
		var course CourseRef
		if err := rows.Scan(&course.ID, &course.Name, &course.Teacher, &course.Term); err != nil {
			return nil, err
		}
		courses = append(courses, course)
	}
	return courses, rows.Err()
}

type CreditConfirmation struct {
	Value  float64
	Source string
}

func (s *Store) CourseCreditConfirmations(ctx context.Context, userID int64) (map[string]CreditConfirmation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT course_id, value, source FROM course_credit_confirmations WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make(map[string]CreditConfirmation)
	for rows.Next() {
		var id string
		var item CreditConfirmation
		if err := rows.Scan(&id, &item.Value, &item.Source); err != nil {
			return nil, err
		}
		items[id] = item
	}
	return items, rows.Err()
}

func (s *Store) ConfirmCourseCredit(ctx context.Context, binding BingyanBinding, courseID string, item CreditConfirmation) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO course_credit_confirmations (user_id, course_id, value, source, confirmed_at)
		SELECT ?, ?, ?, ?, ? WHERE EXISTS (
			SELECT 1 FROM bingyan_course_refs c JOIN bingyan_bindings b USING (user_id, generation)
			WHERE c.user_id = ? AND c.generation = ? AND c.course_id = ? AND b.status = 'connected')
		ON CONFLICT (user_id, course_id) DO UPDATE SET value = excluded.value,
			source = excluded.source, confirmed_at = excluded.confirmed_at`,
		binding.UserID, courseID, item.Value, item.Source, time.Now().UnixMilli(),
		binding.UserID, binding.Generation, courseID)
	return requireUpdatedBinding(result, err)
}

func (s *Store) CreditCurriculum(ctx context.Context, userID int64) (*academic.Curriculum, error) {
	items, err := s.creditCurriculumChoices(ctx, userID)
	if err != nil || len(items) != 1 {
		return nil, err
	}
	item, err := s.Curriculum(ctx, items[0].ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &item, err
}

func (s *Store) CreditCurricula(ctx context.Context, userID int64) ([]academic.Curriculum, error) {
	choices, err := s.creditCurriculumChoices(ctx, userID)
	if err != nil {
		return nil, err
	}
	items := make([]academic.Curriculum, 0, len(choices))
	for _, choice := range choices {
		item, err := s.Curriculum(ctx, choice.ID)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Store) creditCurriculumChoices(ctx context.Context, userID int64) ([]CurriculumChoice, error) {
	profile, err := s.Profile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		// Legacy accounts can explicitly select a published plan before completing their profile.
		var selected CurriculumChoice
		err = s.db.QueryRowContext(ctx, `SELECT c.id FROM academic_curriculum_selections s
			JOIN academic_curricula c ON c.id = s.curriculum_id
			WHERE s.user_id = ? AND c.status = 'published'`, userID).Scan(&selected.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []CurriculumChoice{selected}, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := s.Curricula(ctx, userID, profile.Department, profile.Major, profile.EntryYear, "")
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Selected {
			return []CurriculumChoice{item}, nil
		}
	}
	return items, nil
}

func (s *Store) ClearCourseCredit(ctx context.Context, binding BingyanBinding, courseID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM course_credit_confirmations WHERE user_id=? AND course_id=?
		AND EXISTS(SELECT 1 FROM bingyan_bindings WHERE user_id=? AND generation=? AND status='connected')`,
		binding.UserID, courseID, binding.UserID, binding.Generation)
	return err
}
