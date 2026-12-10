package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"hustorbit-backend/internal/academic"
)

type GradeImportRow struct {
	Row             int                   `json:"row"`
	Grade           *academic.GradeInput  `json:"grade,omitempty"`
	Draft           json.RawMessage       `json:"draft,omitempty"`
	Existing        *academic.GradeRecord `json:"existing,omitempty"`
	ExistingVersion string                `json:"existingVersion,omitempty"`
	Status          string                `json:"status"`
	Message         string                `json:"message,omitempty"`
	Skip            bool                  `json:"-"`
	ReplaceVersion  string                `json:"-"`
}

func (s *Store) ImportGrades(ctx context.Context, userID int64, rows []GradeImportRow, commit bool) (blocked bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	known, err := listGrades(ctx, tx, userID)
	if err != nil {
		return false, err
	}

	for index := range rows {
		row := &rows[index]
		switch {
		case row.Skip:
			row.Status = "skipped"
			continue
		case row.Grade == nil:
			blocked = true
			continue
		}
		row.Status = "new"
		for i, previous := range known {
			if !sameGradeAttempt(previous.GradeInput, *row.Grade) {
				continue
			}
			if previous.Score == row.Grade.Score && previous.Credits == row.Grade.Credits &&
				(previous.Category == row.Grade.Category || row.Grade.Category == "") &&
				(row.Grade.GradeLabel == "" || row.Grade.GradeLabel == previous.GradeLabel) &&
				(row.Grade.Instructor == "" || row.Grade.Instructor == previous.Instructor) &&
				(row.Grade.GradedOn == "" || row.Grade.GradedOn == previous.GradedOn) {
				row.Status = "duplicate"
				break
			}
			if previous.ID != "" {
				row.Existing = &previous
				body, _ := json.Marshal(previous)
				row.ExistingVersion = catalogHash(body)
			}
			if row.ExistingVersion != "" && row.ReplaceVersion == row.ExistingVersion {
				row.Status = "replace"
				known[i] = academic.GradeRecord{GradeInput: *row.Grade}
			} else {
				row.Status = "conflict"
				row.Message = "同一课程和学期存在不同的记录"
				blocked = true
			}
			break
		}
		if row.Status == "new" && row.ReplaceVersion != "" {
			row.Status, row.Message = "conflict", "原记录已变更，请重新预览"
			blocked = true
		}
		if row.Status == "new" {
			known = append(known, academic.GradeRecord{GradeInput: *row.Grade})
		}
	}
	if !commit || blocked {
		return blocked, nil
	}

	now := time.Now().UnixMilli()
	for _, row := range rows {
		switch row.Status {
		case "new":
			if _, err := scanGrade(insertGrade(ctx, tx, userID, *row.Grade, "import", now)); err != nil {
				return false, err
			}
		case "replace":
			if _, err := scanGrade(updateGrade(ctx, tx, userID, row.Existing.ID, *row.Grade, "import", now)); err != nil {
				return false, err
			}
			if err := markGradeScenarios(ctx, tx, userID, row.Existing.GradeInput); err != nil {
				return false, err
			}
		default:
			continue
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
	if a.Instructor != "" && b.Instructor != "" && a.Instructor != b.Instructor {
		return false
	}
	return strings.EqualFold(strings.Join(strings.Fields(a.Name), ""), strings.Join(strings.Fields(b.Name), ""))
}
