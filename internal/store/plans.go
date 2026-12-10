package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"hustorbit-backend/internal/competition"
)

var (
	ErrPlanNode    = errors.New("task references an unknown official node")
	ErrPlanChanged = errors.New("plan or competition changed")
)

type PlanTask struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	DueDate *string `json:"dueDate"`
	Done    bool    `json:"done"`
	NodeID  *string `json:"affectedBy"`
}

type CompetitionPlan struct {
	Current     competition.Edition
	Baseline    *competition.Edition
	Tasks       []PlanTask
	WeeklyHours *float64
	UpdatedAt   time.Time
	version     int
}

func (s *Store) Plan(ctx context.Context, userID int64, editionID string) (CompetitionPlan, error) {
	return readPlan(ctx, s.db, userID, editionID)
}

func readPlan(ctx context.Context, db queryer, userID int64, editionID string) (CompetitionPlan, error) {
	var plan CompetitionPlan
	var current, tasks string
	var baseline sql.NullString
	var updatedAt int64
	err := db.QueryRowContext(ctx, `SELECT catalog.payload, catalog.version, old.payload,
			COALESCE(p.tasks, '[]'), COALESCE(p.updated_at, unixepoch(v.imported_at) * 1000),
			COALESCE((SELECT hours FROM profile_week_hours week WHERE week.user_id = ? AND week.week_start = ?),
				json_extract(profile.preferences_json, '$.weekly_hours'))
		FROM current_competition_editions catalog
		JOIN competition_edition_versions v ON v.edition_id = catalog.edition_id AND v.version = catalog.version
		LEFT JOIN competition_plans p ON p.edition_id = catalog.edition_id AND p.user_id = ?
		LEFT JOIN competition_edition_versions old ON old.edition_id = p.edition_id AND old.version = p.acknowledged_version
		LEFT JOIN student_profiles profile ON profile.user_id = ?
		WHERE catalog.edition_id = ? AND catalog.publication_status IN ('published', 'cancelled')`,
		userID, beijingWeekStart(time.Now()), userID, userID, editionID).
		Scan(&current, &plan.version, &baseline, &tasks, &updatedAt, &plan.WeeklyHours)
	if err != nil {
		return plan, err
	}
	if err := json.Unmarshal([]byte(current), &plan.Current); err != nil {
		return plan, err
	}
	if baseline.Valid {
		plan.Baseline = new(competition.Edition)
		if err := json.Unmarshal([]byte(baseline.String), plan.Baseline); err != nil {
			return plan, err
		}
	}
	if err := json.Unmarshal([]byte(tasks), &plan.Tasks); err != nil {
		return plan, err
	}
	plan.UpdatedAt = time.UnixMilli(updatedAt)
	return plan, nil
}

type PlanWriteOptions struct {
	// AppendVersion pins an append to the published competition used for the preview.
	AppendVersion int
	// IfUpdatedAt protects a full replacement made from a previously read plan.
	IfUpdatedAt *time.Time
}

func (s *Store) SavePlanTasks(ctx context.Context, userID int64, editionID string, tasks []PlanTask, options PlanWriteOptions) (CompetitionPlan, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CompetitionPlan{}, err
	}
	defer tx.Rollback()
	plan, err := readPlan(ctx, tx, userID, editionID)
	if err != nil {
		return CompetitionPlan{}, err
	}
	if options.IfUpdatedAt != nil && !options.IfUpdatedAt.Equal(plan.UpdatedAt) {
		return CompetitionPlan{}, ErrPlanChanged
	}
	if options.AppendVersion != 0 {
		var changed bool
		tasks, changed = appendNewPlanTasks(plan.Tasks, tasks)
		if !changed {
			return plan, nil
		}
		if plan.version != options.AppendVersion || plan.Current.PublicationStatus != "published" {
			return CompetitionPlan{}, ErrPlanChanged
		}
		// Personal plans are navigated from the favorites list.
		if _, err := tx.ExecContext(ctx, `INSERT INTO competition_favorites (user_id, edition_id, created_at)
			VALUES (?, ?, ?) ON CONFLICT (user_id, edition_id) DO NOTHING`, userID, editionID, time.Now().UnixMilli()); err != nil {
			return CompetitionPlan{}, err
		}
	}
	if err := plan.updateTasks(tasks); err != nil {
		return CompetitionPlan{}, err
	}
	encoded, err := json.Marshal(plan.Tasks)
	if err != nil {
		return CompetitionPlan{}, err
	}
	updatedAt := max(time.Now().UnixMilli(), plan.UpdatedAt.UnixMilli()+1)
	_, err = tx.ExecContext(ctx, `INSERT INTO competition_plans
		(user_id, edition_id, acknowledged_version, tasks, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, edition_id) DO UPDATE SET tasks = excluded.tasks, updated_at = excluded.updated_at`,
		userID, editionID, plan.version, string(encoded), updatedAt)
	if err != nil {
		return CompetitionPlan{}, err
	}
	if err := tx.Commit(); err != nil {
		return CompetitionPlan{}, err
	}
	plan.UpdatedAt = time.UnixMilli(updatedAt)
	return plan, nil
}

func appendNewPlanTasks(existing, incoming []PlanTask) ([]PlanTask, bool) {
	seen := make(map[string]bool, len(existing))
	for _, task := range existing {
		seen[task.ID] = true
	}
	tasks := existing
	for _, task := range incoming {
		if !seen[task.ID] {
			tasks = append(tasks, task)
		}
	}
	return tasks, len(tasks) != len(existing)
}

func (p *CompetitionPlan) updateTasks(tasks []PlanTask) error {
	nodes := make(map[string]bool)
	for _, node := range p.Current.OfficialNodes() {
		nodes[node.ID] = true
	}
	if p.Baseline != nil {
		for _, node := range p.Baseline.OfficialNodes() {
			nodes[node.ID] = true
		}
	}
	previous := make(map[string]*string, len(p.Tasks))
	for _, task := range p.Tasks {
		previous[task.ID] = task.NodeID
	}
	replacement := make([]PlanTask, 0, len(tasks))
	for _, task := range tasks {
		if task.NodeID == nil {
			// The API returns null for an anchor with no pending change.
			// Preserve that anchor when the same task is saved again.
			task.NodeID = previous[task.ID]
		} else if !nodes[*task.NodeID] {
			return fmt.Errorf("%w: %s", ErrPlanNode, *task.NodeID)
		}
		replacement = append(replacement, task)
	}
	p.Tasks = replacement
	return nil
}

func (s *Store) AcknowledgePlan(ctx context.Context, userID int64, editionID string) error {
	// Read and acknowledge the same published revision in one SQLite statement.
	_, err := s.db.ExecContext(ctx, `UPDATE competition_plans AS p
		SET acknowledged_version = current.version, updated_at = ?
		FROM current_competition_editions AS current
		WHERE p.user_id = ? AND p.edition_id = ? AND current.edition_id = p.edition_id
			AND current.publication_status IN ('published', 'cancelled')
			AND p.acknowledged_version <> current.version`, time.Now().UnixMilli(), userID, editionID)
	return err
}
