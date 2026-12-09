package store

import (
	"context"
	"strings"
	"time"

	"hustorbit-backend/internal/academic"
)

type GradeImportRow struct {
	Row     int                  `json:"row"`
	Grade   *academic.GradeInput `json:"grade,omitempty"`
	Status  string               `json:"status"`
	Message string               `json:"message,omitempty"`
}

func (s *Store) ImportGrades(ctx context.Context, userID int64, rows []GradeImportRow, commit bool) (blocked bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	existing, err := listGrades(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	known := make([]academic.GradeInput, 0, len(existing)+len(rows))
	for _, item := range existing {
		known = append(known, item.GradeInput)
	}
	for index := range rows {
		row := &rows[index]
		if row.Grade == nil {
			blocked = true
			continue
		}
		row.Status = "new"
		for _, previous := range known {
			if !sameGradeAttempt(previous, *row.Grade) {
				continue
			}
			if previous.Score == row.Grade.Score && previous.Credits == row.Grade.Credits &&
				(previous.Category == row.Grade.Category || row.Grade.Category == "") {
				row.Status = "duplicate"
			} else {
				row.Status = "conflict"
				row.Message = "同一课程和学期已有不同的成绩、学分或类别，请核对后重试"
				blocked = true
			}
			break
		}
		if row.Status == "new" {
			known = append(known, *row.Grade)
		}
	}
	if !commit || blocked {
		return blocked, nil
	}
	now := time.Now().UnixMilli()
	for _, row := range rows {
		if row.Status != "new" {
			continue
		}
		if _, err := scanGrade(insertGrade(ctx, tx, userID, *row.Grade, "import", now)); err != nil {
			return false, err
		}
		if err := markGradeScenarios(ctx, tx, userID, *row.Grade); err != nil {
			return false, err
		}
	}
	return false, tx.Commit()
}

func sameGradeAttempt(a, b academic.GradeInput) bool {
	if a.Term != b.Term || a.Retake != b.Retake {
		return false
	}
	if a.CourseCode != "" && b.CourseCode != "" {
		return strings.EqualFold(a.CourseCode, b.CourseCode)
	}
	if a.CourseID != "" && b.CourseID != "" {
		return a.CourseID == b.CourseID
	}
	return strings.EqualFold(strings.Join(strings.Fields(a.Name), ""), strings.Join(strings.Fields(b.Name), ""))
}
