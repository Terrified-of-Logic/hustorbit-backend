package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"hustorbit-backend/internal/academic"
)

var ErrScenarioPolicy = errors.New("scenario requires a published policy")

const scenarioColumns = "id, name, COALESCE(policy_id, ''), course_ids, expected, stale, updated_at"

func (s *Store) Scenarios(ctx context.Context, userID int64) ([]academic.Scenario, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+scenarioColumns+
		" FROM academic_scenarios WHERE user_id = ? ORDER BY updated_at DESC, id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]academic.Scenario, 0)
	for rows.Next() {
		item, err := scanScenario(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SaveScenario(ctx context.Context, userID int64, id string, input academic.ScenarioInput, createID string) (academic.Scenario, error) {
	courses, err := json.Marshal(input.CourseIDs)
	if err != nil {
		return academic.Scenario{}, err
	}
	expected, err := json.Marshal(input.Expected)
	if err != nil {
		return academic.Scenario{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return academic.Scenario{}, err
	}
	defer tx.Rollback()
	if id == "" && createID != "" {
		existing, err := scanScenario(tx.QueryRowContext(ctx, "SELECT "+scenarioColumns+
			" FROM academic_scenarios WHERE user_id = ? AND id = ?", userID, createID))
		switch {
		case err == nil:
			return existing, nil
		case !errors.Is(err, sql.ErrNoRows):
			return academic.Scenario{}, err
		}
	}
	if input.PolicyID != "" {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM academic_policies WHERE id = ? AND status = 'published')`, input.PolicyID).Scan(&exists)
		if err != nil {
			return academic.Scenario{}, err
		}
		if !exists {
			return academic.Scenario{}, ErrScenarioPolicy
		}
	}
	now := time.Now().UnixMilli()
	var row *sql.Row
	if id == "" {
		if createID == "" {
			createID = "sc_" + rand.Text()
		}
		row = tx.QueryRowContext(ctx, `INSERT INTO academic_scenarios
			(user_id, id, policy_id, name, course_ids, expected, updated_at)
			VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?) RETURNING `+scenarioColumns,
			userID, createID, input.PolicyID, input.Name, string(courses), string(expected), now)
	} else {
		row = tx.QueryRowContext(ctx, `UPDATE academic_scenarios SET policy_id = NULLIF(?, ''), name = ?, course_ids = ?,
			expected = ?, stale = 0, updated_at = ? WHERE user_id = ? AND id = ? RETURNING `+scenarioColumns,
			input.PolicyID, input.Name, string(courses), string(expected), now, userID, id)
	}
	item, err := scanScenario(row)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

func (s *Store) DeleteScenario(ctx context.Context, userID int64, id string) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM academic_scenarios WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}

func scanScenario(row interface{ Scan(...any) error }) (academic.Scenario, error) {
	var item academic.Scenario
	var courses, expected []byte
	var updatedAt int64
	if err := row.Scan(&item.ID, &item.Name, &item.PolicyID, &courses, &expected, &item.Stale, &updatedAt); err != nil {
		return item, err
	}
	if err := json.Unmarshal(courses, &item.CourseIDs); err != nil {
		return item, err
	}
	err := json.Unmarshal(expected, &item.Expected)
	item.UpdatedAt = time.UnixMilli(updatedAt)
	return item, err
}
