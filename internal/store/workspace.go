package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

type ManualCourse struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Term       string  `json:"term"`
	Credits    float64 `json:"credits"`
	Category   string  `json:"category"`
	CourseCode string  `json:"courseCode"`
}

type ScheduleEvent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Date    string `json:"date"`
	Period  int    `json:"period"`
}

func (s *Store) ManualCourses(ctx context.Context, user int64) ([]ManualCourse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, term, credits, category, course_code FROM manual_courses
		WHERE user_id = ? ORDER BY term DESC, name, id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ManualCourse{}
	for rows.Next() {
		var item ManualCourse
		if err := rows.Scan(&item.ID, &item.Name, &item.Term, &item.Credits, &item.Category, &item.CourseCode); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SaveManualCourse(ctx context.Context, user int64, course ManualCourse) (ManualCourse, error) {
	if course.ID == "" {
		course.ID = "manual-" + rand.Text()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO manual_courses (user_id,id,name,term,credits,category,course_code)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(user_id,id) DO UPDATE SET
		name=excluded.name,term=excluded.term,credits=excluded.credits,category=excluded.category,course_code=excluded.course_code`,
		user, course.ID, course.Name, course.Term, course.Credits, course.Category, course.CourseCode)
	return course, err
}

func (s *Store) DeleteManualCourse(ctx context.Context, user int64, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireAffected(tx.ExecContext(ctx, "DELETE FROM manual_courses WHERE user_id = ? AND id = ?", user, id)); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM course_preferences WHERE user_id = ? AND course_id = ?",
		"DELETE FROM curriculum_memberships WHERE user_id = ? AND course_id = ?",
		"UPDATE academic_scenarios SET stale = 1 WHERE user_id = ? AND ? IN (SELECT value FROM json_each(course_ids))",
	} {
		if _, err := tx.ExecContext(ctx, query, user, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CoursePreferences(ctx context.Context, user int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT course_id, difficulty FROM course_preferences WHERE user_id = ?", user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := map[string]string{}
	for rows.Next() {
		var id, difficulty string
		if err := rows.Scan(&id, &difficulty); err != nil {
			return nil, err
		}
		items[id] = difficulty
	}
	return items, rows.Err()
}

func (s *Store) SaveCourseDifficulty(ctx context.Context, user int64, courseID string, difficulty string) error {
	if difficulty == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM course_preferences WHERE user_id = ? AND course_id = ?", user, courseID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO course_preferences (user_id,course_id,difficulty) VALUES (?,?,?)
		ON CONFLICT(user_id,course_id) DO UPDATE SET difficulty=excluded.difficulty`, user, courseID, difficulty)
	return err
}

func (s *Store) ScheduleEvents(ctx context.Context, user int64, from, to string) ([]ScheduleEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,content,date,period FROM schedule_events WHERE user_id = ?
		AND (? = '' OR date >= ?) AND (? = '' OR date <= ?) ORDER BY date,period,id`, user, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ScheduleEvent{}
	for rows.Next() {
		var event ScheduleEvent
		if err := rows.Scan(&event.ID, &event.Name, &event.Content, &event.Date, &event.Period); err != nil {
			return nil, err
		}
		items = append(items, event)
	}
	return items, rows.Err()
}

func (s *Store) CreateScheduleEvent(ctx context.Context, user int64, event ScheduleEvent) (ScheduleEvent, error) {
	event.ID = "ev_" + rand.Text()
	_, err := s.db.ExecContext(ctx, "INSERT INTO schedule_events (id,user_id,name,content,date,period) VALUES (?,?,?,?,?,?)",
		event.ID, user, event.Name, event.Content, event.Date, event.Period)
	return event, err
}

func (s *Store) DeleteScheduleEvent(ctx context.Context, user int64, id string) error {
	return requireAffected(s.db.ExecContext(ctx, "DELETE FROM schedule_events WHERE user_id = ? AND id = ?", user, id))
}

type CurriculumMembership struct {
	CourseID string `json:"courseId"`
	ModuleID string `json:"moduleId"`
}

func (s *Store) CurriculumMemberships(ctx context.Context, user int64, id string) ([]CurriculumMembership, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT course_id, module_id FROM curriculum_memberships WHERE user_id = ? AND curriculum_id = ? ORDER BY course_id", user, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CurriculumMembership{}
	for rows.Next() {
		var item CurriculumMembership
		if err := rows.Scan(&item.CourseID, &item.ModuleID); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SetCurriculumMembership(ctx context.Context, user int64, id string, item CurriculumMembership) error {
	if item.ModuleID == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM curriculum_memberships WHERE user_id = ? AND curriculum_id = ? AND course_id = ?", user, id, item.CourseID)
		return err
	}
	return requireAffected(s.db.ExecContext(ctx, `INSERT INTO curriculum_memberships (user_id,curriculum_id,course_id,module_id)
		SELECT ?,c.id,?,? FROM academic_curricula c WHERE c.id = ? AND c.status = 'published'
			AND EXISTS (SELECT 1 FROM json_each(c.payload,'$.modules') m WHERE json_extract(m.value,'$.id') = ?)
			AND (
				EXISTS (SELECT 1 FROM manual_courses WHERE user_id = ? AND id = ?)
				OR EXISTS (SELECT 1 FROM academic_grades WHERE user_id = ? AND id = ?)
				OR EXISTS (SELECT 1 FROM bingyan_course_refs WHERE user_id = ? AND course_id = ?)
			)
		ON CONFLICT(user_id,curriculum_id,course_id) DO UPDATE SET module_id=excluded.module_id`,
		user, item.CourseID, item.ModuleID, id, item.ModuleID, user, item.CourseID, user, item.CourseID, user, item.CourseID))
}

type ExtracurricularCredit struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Pool    string  `json:"pool"`
	Credits float64 `json:"credits"`
}

func (s *Store) ExtracurricularCredits(ctx context.Context, user int64, curriculumID string) ([]ExtracurricularCredit, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,pool,credits FROM extracurricular_credits WHERE user_id = ? AND curriculum_id = ? ORDER BY name,id", user, curriculumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ExtracurricularCredit{}
	for rows.Next() {
		var item ExtracurricularCredit
		if err := rows.Scan(&item.ID, &item.Name, &item.Pool, &item.Credits); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) AddExtracurricularCredit(ctx context.Context, user int64, curriculumID string, credit ExtracurricularCredit) (ExtracurricularCredit, error) {
	credit.ID = "ec_" + rand.Text()
	return credit, requireAffected(s.db.ExecContext(ctx, `INSERT INTO extracurricular_credits (id, user_id, curriculum_id, name, pool, credits)
		SELECT ?,?,id,?,?,? FROM academic_curricula WHERE id = ? AND status = 'published'`,
		credit.ID, user, credit.Name, credit.Pool, credit.Credits, curriculumID))
}

func (s *Store) DeleteExtracurricularCredit(ctx context.Context, user int64, curriculumID, id string) error {
	return requireAffected(s.db.ExecContext(ctx, "DELETE FROM extracurricular_credits WHERE user_id = ? AND curriculum_id = ? AND id = ?", user, curriculumID, id))
}

func requireAffected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}

func IsMissing(err error) bool { return errors.Is(err, sql.ErrNoRows) }
