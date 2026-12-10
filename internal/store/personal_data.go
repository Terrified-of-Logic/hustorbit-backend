package store

import (
	"context"
	"encoding/json"
)

var exportQueries = map[string]string{
	"teams": `SELECT json_group_array(json_object('id',t.id,'name',t.name,'competitionId',t.competition_id))
		FROM team_members member JOIN teams t ON member.team_id=t.id WHERE member.user_id=?`,
	"teamApplications": `SELECT json_group_array(json_object('teamId',team_id,'status',status)) FROM team_applications WHERE user_id=?`,
	"grades": `SELECT json_group_array(json_object('id',id,'courseId',course_id,'name',name,'term',term,
		'score',score,'gradeLabel',grade_label,'gradedOn',graded_on,'instructor',instructor,'credits',credits,'courseCode',course_code,'retake',retake,'source',source,'category',category))
		FROM academic_grades WHERE user_id = ?`,
	"favorites":               `SELECT json_group_array(edition_id) FROM competition_favorites WHERE user_id = ?`,
	"plans":                   `SELECT json_group_array(json_object('competitionId',edition_id,'tasks',json(tasks))) FROM competition_plans WHERE user_id = ?`,
	"scenarios":               `SELECT json_group_array(json_object('id',id,'name',name,'policyId',policy_id,'courseIds',json(course_ids),'expected',json(expected),'stale',stale)) FROM academic_scenarios WHERE user_id = ?`,
	"events":                  `SELECT json_group_array(json_object('id',id,'name',name,'content',content,'date',date,'period',period)) FROM schedule_events WHERE user_id = ?`,
	"manualCourses":           `SELECT json_group_array(json_object('id',id,'name',name,'term',term,'credits',credits,'category',category,'courseCode',course_code)) FROM manual_courses WHERE user_id = ?`,
	"coursePreferences":       `SELECT json_group_object(course_id,difficulty) FROM course_preferences WHERE user_id = ?`,
	"curriculumMemberships":   `SELECT json_group_array(json_object('curriculumId',curriculum_id,'courseId',course_id,'moduleId',module_id)) FROM curriculum_memberships WHERE user_id = ?`,
	"extracurricularCredits":  `SELECT json_group_array(json_object('curriculumId',curriculum_id,'name',name,'pool',pool,'credits',credits)) FROM extracurricular_credits WHERE user_id = ?`,
	"courseCredits":           `SELECT json_group_array(json_object('courseId',course_id,'value',value,'source',source)) FROM course_credit_confirmations WHERE user_id = ?`,
	"conversations":           `SELECT json_group_array(json_object('sessionId',session_id,'messageId',message_id,'message',message,'status',status)) FROM profile_extraction_jobs WHERE user_id = ?`,
	"chatTurns":               `SELECT json_group_array(json_object('sessionId',session_id,'messageId',message_id,'message',question,'reply',reply,'sources',json(sources),'createdAt',created_at)) FROM ai_chat_turns WHERE user_id = ?`,
	"weekHours":               `SELECT json_group_array(json_object('weekStart',week_start,'hours',hours,'source',source)) FROM profile_week_hours WHERE user_id = ?`,
	"notificationPreferences": `SELECT json_group_object(event_type,enabled) FROM notification_preferences WHERE user_id = ?`,
}

func (s *Store) ExportPersonalData(ctx context.Context, userID int64) (map[string]json.RawMessage, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result := make(map[string]json.RawMessage, len(exportQueries))
	for key, query := range exportQueries {
		var data []byte
		if err := tx.QueryRowContext(ctx, query, userID).Scan(&data); err != nil {
			return nil, err
		}
		result[key] = json.RawMessage(data)
	}
	return result, tx.Commit()
}

func (s *Store) ClearPersonalData(ctx context.Context, userID int64, scope string) error {
	var statements []string
	switch scope {
	case "grades":
		statements = []string{
			"DELETE FROM curriculum_memberships WHERE user_id=? AND course_id IN (SELECT id FROM academic_grades WHERE user_id=?1)",
			"DELETE FROM academic_grades WHERE user_id=?",
			"UPDATE academic_scenarios SET stale=1 WHERE user_id=?",
		}
	case "plans":
		statements = []string{"DELETE FROM competition_plans WHERE user_id=?", "DELETE FROM notifications WHERE user_id=? AND event_type='task_due'"}
	case "scenarios":
		statements = []string{"DELETE FROM academic_scenarios WHERE user_id=?"}
	case "conversations":
		statements = []string{
			"DELETE FROM ai_chat_turns WHERE user_id=?",
			"DELETE FROM profile_extraction_jobs WHERE user_id=?",
		}
	case "profile-fields":
		statements = []string{
			`UPDATE student_profiles SET preferences_json='{}',field_meta_json='{}',version=version+1,updated_at=unixepoch()*1000 WHERE user_id=?`,
			"DELETE FROM student_profile_revisions WHERE user_id=?",
			"DELETE FROM profile_extraction_jobs WHERE user_id=?",
			"DELETE FROM profile_week_hours WHERE user_id=?",
		}
	default:
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range statements {
		if _, err := tx.ExecContext(ctx, query, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteAccount(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := transferTeamOwnership(ctx, tx, userID, ""); err != nil {
		return err
	}
	if err := requireAffected(tx.ExecContext(ctx, "DELETE FROM users WHERE id = ?", userID)); err != nil {
		return err
	}
	return tx.Commit()
}
