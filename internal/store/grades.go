package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"hustorbit-backend/internal/academic"
)

const gradeColumns = "id, course_id, name, term, score, credits, course_code, retake, source, confirmed_at, category, instructor, grade_label, graded_on"

func (s *Store) Grades(ctx context.Context, userID int64) ([]academic.GradeRecord, error) {
	return listGrades(ctx, s.db, userID)
}

func listGrades(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, userID int64) ([]academic.GradeRecord, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+gradeColumns+
		" FROM academic_grades WHERE user_id = ? ORDER BY term DESC, confirmed_at DESC, id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]academic.GradeRecord, 0)
	for rows.Next() {
		item, err := scanGrade(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SaveGrade(ctx context.Context, userID int64, id string, input academic.GradeInput) (academic.GradeRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return academic.GradeRecord{}, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var row *sql.Row
	var previous academic.GradeRecord
	if id == "" {
		row = insertGrade(ctx, tx, userID, input, "manual", now)
	} else {
		previous, err = scanGrade(tx.QueryRowContext(ctx, "SELECT "+gradeColumns+
			" FROM academic_grades WHERE user_id = ? AND id = ?", userID, id))
		if err != nil {
			return academic.GradeRecord{}, err
		}
		if previous.GradeInput == input {
			return previous, nil
		}
		row = updateGrade(ctx, tx, userID, id, input, previous.Source, now)
	}
	saved, err := scanGrade(row)
	if err != nil {
		return academic.GradeRecord{}, err
	}
	if err := markGradeScenarios(ctx, tx, userID, input); err != nil {
		return academic.GradeRecord{}, err
	}
	if previous.ID != "" && (previous.Term != input.Term || previous.CourseID != input.CourseID || previous.CourseCode != input.CourseCode) {
		if err := markGradeScenarios(ctx, tx, userID, previous.GradeInput); err != nil {
			return academic.GradeRecord{}, err
		}
	}
	if id == "" && strings.HasPrefix(input.CourseID, "manual-") {
		if _, err := tx.ExecContext(ctx, "DELETE FROM manual_courses WHERE user_id=? AND id=?", userID, input.CourseID); err != nil {
			return academic.GradeRecord{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE curriculum_memberships SET course_id=? WHERE user_id=? AND course_id=?`,
			saved.ID, userID, input.CourseID); err != nil {
			return academic.GradeRecord{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return academic.GradeRecord{}, err
	}
	return saved, nil
}

func insertGrade(ctx context.Context, tx *sql.Tx, userID int64, input academic.GradeInput, source string, now int64) *sql.Row {
	return tx.QueryRowContext(ctx, `INSERT INTO academic_grades
		(user_id, id, course_id, name, term, score, credits, course_code, retake, source, confirmed_at, category, instructor, grade_label, graded_on)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+gradeColumns,
		userID, "gr_"+rand.Text(), input.CourseID, input.Name, input.Term, input.Score,
		input.Credits, input.CourseCode, input.Retake, source, now, input.Category, input.Instructor, input.GradeLabel, input.GradedOn)
}

func updateGrade(ctx context.Context, tx *sql.Tx, userID int64, id string, input academic.GradeInput, source string, now int64) *sql.Row {
	return tx.QueryRowContext(ctx, `UPDATE academic_grades SET course_id=?,name=?,term=?,score=?,credits=?,course_code=?,retake=?,source=?,
		confirmed_at=?,category=?,instructor=?,grade_label=?,graded_on=? WHERE user_id=? AND id=? RETURNING `+gradeColumns,
		input.CourseID, input.Name, input.Term, input.Score, input.Credits, input.CourseCode, input.Retake, source, now, input.Category,
		input.Instructor, input.GradeLabel, input.GradedOn, userID, id)
}

func (s *Store) DeleteGrade(ctx context.Context, userID int64, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	deleted, err := scanGrade(tx.QueryRowContext(ctx, `DELETE FROM academic_grades
		WHERE user_id = ? AND id = ? RETURNING `+gradeColumns, userID, id))
	if err != nil {
		return err
	}
	if err := markGradeScenarios(ctx, tx, userID, deleted.GradeInput); err != nil {
		return err
	}
	return tx.Commit()
}

func scanGrade(row interface{ Scan(...any) error }) (academic.GradeRecord, error) {
	var item academic.GradeRecord
	var confirmedAt int64
	err := row.Scan(&item.ID, &item.CourseID, &item.Name, &item.Term, &item.Score,
		&item.Credits, &item.CourseCode, &item.Retake, &item.Source, &confirmedAt, &item.Category, &item.Instructor, &item.GradeLabel, &item.GradedOn)
	item.ConfirmedAt = time.UnixMilli(confirmedAt)
	return item, err
}

func markGradeScenarios(ctx context.Context, tx *sql.Tx, userID int64, grade academic.GradeInput) error {
	// Scenarios use confirmed grades as well as their simulated courses. A grade
	// can safely be ignored only if it is outside a verified term scope for
	// the user's confirmed profile and does not match a simulated course.
	_, err := tx.ExecContext(ctx, `UPDATE academic_scenarios AS s SET stale = 1
		WHERE s.user_id = :user AND s.stale = 0 AND (
			EXISTS (SELECT 1 FROM json_each(s.course_ids) c
				WHERE (:course_id <> '' AND c.value IN (:course_id, :course_id || ':' || :term, :course_id || ':' || :term || ':in_progress'))
					OR (:course_code <> '' AND c.value = :course_code))
			OR NOT EXISTS (
				SELECT 1 FROM academic_policies p
				JOIN student_profiles profile ON profile.user_id = s.user_id
					AND profile.department = p.college AND profile.target_recommendation_year = p.cohort
				WHERE p.id = s.policy_id AND p.status = 'published' AND p.first_academic_years > 0
					AND :year > 0 AND (:year < profile.entry_year OR :year >= profile.entry_year + p.first_academic_years)
			)
		)`, sql.Named("user", userID), sql.Named("course_id", grade.CourseID),
		sql.Named("course_code", grade.CourseCode), sql.Named("term", grade.Term), sql.Named("year", academicTermYear(grade.Term)))
	return err
}

func academicTermYear(value string) int {
	if len(value) != 5 || (value[4] != '1' && value[4] != '2') {
		return 0
	}
	year, err := strconv.Atoi(value[:4])
	if err != nil || year < 1900 || year > 9999 {
		return 0
	}
	return year
}
