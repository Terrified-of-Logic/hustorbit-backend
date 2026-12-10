package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrTeamFull = errors.New("team is full")

type TeamInput struct {
	Name          string   `json:"name"`
	CompetitionID string   `json:"competitionId"`
	Intro         string   `json:"intro"`
	MaxSize       int      `json:"maxSize"`
	NeededRoles   []string `json:"neededRoles"`
}
type TeamMember struct {
	ID       string `json:"id"`
	Nickname string `json:"nickname"`
	Role     string `json:"role"`
}
type TeamApplication struct {
	UserID   string `json:"userId"`
	Nickname string `json:"nickname"`
}
type TeamTask struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	AssigneeID *string `json:"assigneeId"`
	Done       bool    `json:"done"`
}
type Team struct {
	TeamInput
	ID                string            `json:"id"`
	OwnerID           string            `json:"ownerId"`
	MemberCount       int               `json:"memberCount"`
	Mine              bool              `json:"mine"`
	ApplicationStatus string            `json:"applicationStatus,omitempty"`
	Members           []TeamMember      `json:"members"`
	Tasks             []TeamTask        `json:"tasks"`
	Applications      []TeamApplication `json:"applications"`
	Checked           map[string]bool   `json:"checked"`
	CreatedAt         time.Time         `json:"createdAt"`
}

func (s *Store) CreateTeam(ctx context.Context, userID int64, input TeamInput) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	roles, err := json.Marshal(input.NeededRoles)
	if err != nil {
		return "", err
	}
	id := "T-" + rand.Text()[:12]
	now := time.Now().UnixMilli()
	if err := requireAffected(tx.ExecContext(ctx, `INSERT INTO teams(id,owner_id,competition_id,name,intro,max_size,needed_roles,created_at)
		SELECT ?,?,edition_id,?,?,?,?,? FROM current_competition_editions WHERE edition_id=? AND publication_status='published'`,
		id, userID, input.Name, input.Intro, input.MaxSize, string(roles), now, input.CompetitionID)); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_members(team_id,user_id,joined_at) VALUES(?,?,?)", id, userID, now); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (s *Store) Teams(ctx context.Context, userID int64, competitionID string) ([]Team, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.name,t.competition_id,t.intro,t.max_size,t.needed_roles,t.created_at,
		owner.account_key, (SELECT count(*) FROM team_members m WHERE m.team_id=t.id), mine.user_id IS NOT NULL, COALESCE(a.status,''),
		CASE WHEN mine.user_id IS NULL THEN '{}' ELSE t.checked END,
		CASE WHEN mine.user_id IS NULL THEN '[]' ELSE (SELECT json_group_array(json_object(
			'id',u.account_key,'nickname',u.username,'role',CASE WHEN m.user_id=t.owner_id THEN '队长' ELSE '队员' END))
			FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=t.id) END,
		CASE WHEN mine.user_id IS NULL THEN '[]' ELSE (SELECT json_group_array(json_object(
			'id',task.id,'title',task.title,'assigneeId',assigned.account_key,'done',json(CASE WHEN task.done=1 THEN 'true' ELSE 'false' END)))
			FROM team_tasks task LEFT JOIN users assigned ON assigned.id=task.assignee_id WHERE task.team_id=t.id) END,
		CASE WHEN t.owner_id<>? THEN '[]' ELSE (SELECT json_group_array(json_object('userId',u.account_key,'nickname',u.username))
			FROM team_applications p JOIN users u ON p.user_id=u.id WHERE p.team_id=t.id AND p.status='pending') END
		FROM teams t JOIN users owner ON t.owner_id=owner.id
		LEFT JOIN team_members mine ON mine.team_id=t.id AND mine.user_id=?
		LEFT JOIN team_applications a ON a.team_id=t.id AND a.user_id=?
		WHERE mine.user_id IS NOT NULL OR (?='' OR t.competition_id=?)
		ORDER BY mine.user_id IS NULL,t.created_at DESC,t.id LIMIT 200`, userID, userID, userID, competitionID, competitionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Team{}
	for rows.Next() {
		var item Team
		var roles, members, tasks, checked, applications []byte
		var at int64
		if err := rows.Scan(&item.ID, &item.Name, &item.CompetitionID, &item.Intro, &item.MaxSize, &roles, &at, &item.OwnerID,
			&item.MemberCount, &item.Mine, &item.ApplicationStatus, &checked, &members, &tasks, &applications); err != nil {
			return nil, err
		}
		for _, field := range []struct {
			raw   []byte
			value any
		}{
			{roles, &item.NeededRoles}, {members, &item.Members}, {tasks, &item.Tasks}, {checked, &item.Checked}, {applications, &item.Applications},
		} {
			if err := json.Unmarshal(field.raw, field.value); err != nil {
				return nil, err
			}
		}
		item.CreatedAt = time.UnixMilli(at)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ApplyToTeam(ctx context.Context, userID int64, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var maxSize, count int
	var member bool
	err = tx.QueryRowContext(ctx, `SELECT max_size,(SELECT count(*) FROM team_members WHERE team_id=t.id),
		EXISTS(SELECT 1 FROM team_members WHERE team_id=t.id AND user_id=?) FROM teams t WHERE t.id=?`, userID, id).
		Scan(&maxSize, &count, &member)
	if err != nil {
		return err
	}
	if member {
		return nil
	}
	if count >= maxSize {
		return ErrTeamFull
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO team_applications(team_id,user_id,status,created_at) VALUES (?,?,'pending',?)
		ON CONFLICT(team_id,user_id) DO UPDATE SET status='pending' WHERE team_applications.status<>'pending'`,
		id, userID, time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DecideTeamApplication(ctx context.Context, ownerID int64, id, applicant string, accept bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var userID int64
	var count, maxSize int
	err = tx.QueryRowContext(ctx, `SELECT p.user_id,(SELECT count(*) FROM team_members WHERE team_id=t.id),t.max_size
		FROM team_applications p JOIN teams t ON p.team_id=t.id JOIN users u ON p.user_id=u.id
		WHERE t.id=? AND t.owner_id=? AND u.account_key=? AND p.status='pending'`, id, ownerID, applicant).Scan(&userID, &count, &maxSize)
	if err != nil {
		return err
	}
	status := "rejected"
	if accept {
		if count >= maxSize {
			return ErrTeamFull
		}
		status = "accepted"
		if _, err := tx.ExecContext(ctx, "INSERT INTO team_members(team_id,user_id,joined_at) VALUES (?,?,?)", id, userID, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_applications SET status=? WHERE team_id=? AND user_id=?", status, id, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) LeaveTeam(ctx context.Context, userID int64, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireAffected(tx.ExecContext(ctx, "DELETE FROM team_members WHERE team_id=? AND user_id=?", id, userID)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_tasks SET assignee_id=NULL WHERE team_id=? AND assignee_id=?", id, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM team_applications WHERE team_id=? AND user_id=?", id, userID); err != nil {
		return err
	}
	if err := transferTeamOwnership(ctx, tx, userID, id); err != nil {
		return err
	}
	return tx.Commit()
}

func transferTeamOwnership(ctx context.Context, tx *sql.Tx, userID int64, id string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM teams WHERE owner_id=? AND (?='' OR id=?) AND NOT EXISTS
		(SELECT 1 FROM team_members WHERE team_id=teams.id AND user_id<>?)`, userID, id, id, userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE teams SET owner_id=(SELECT user_id FROM team_members WHERE team_id=teams.id AND user_id<>?
		ORDER BY joined_at,user_id LIMIT 1) WHERE owner_id=? AND (?='' OR id=?)`, userID, userID, id, id)
	return err
}

func (s *Store) AddTeamTask(ctx context.Context, userID int64, id, title string, assignee *string) error {
	return requireAffected(s.db.ExecContext(ctx, `INSERT INTO team_tasks (id,team_id,assignee_id,title,created_at)
		SELECT ?,?,u.id,?,? FROM team_members AS caller LEFT JOIN users u ON u.account_key=?
		WHERE caller.team_id=? AND caller.user_id=? AND (? IS NULL OR EXISTS(SELECT 1 FROM team_members WHERE team_id=? AND user_id=u.id))`,
		"tt_"+rand.Text(), id, title, time.Now().UnixMilli(), assignee, id, userID, assignee, id))
}

func (s *Store) UpdateTeamTask(ctx context.Context, userID int64, id, taskID string, done *bool) error {
	if done == nil {
		return requireAffected(s.db.ExecContext(ctx, `DELETE FROM team_tasks WHERE team_id=? AND id=?
			AND EXISTS (SELECT 1 FROM team_members WHERE team_id=? AND user_id=?)`, id, taskID, id, userID))
	}
	return requireAffected(s.db.ExecContext(ctx, `UPDATE team_tasks SET done=? WHERE team_id=? AND id=?
		AND EXISTS (SELECT 1 FROM team_members WHERE team_id=? AND user_id=?)`, *done, id, taskID, id, userID))
}

func (s *Store) SetTeamNode(ctx context.Context, userID int64, id, node string, checked bool) error {
	value := "false"
	if checked {
		value = "true"
	}
	return requireAffected(s.db.ExecContext(ctx, `UPDATE teams SET checked=json_set(checked,?,json(?)) WHERE id=?
		AND EXISTS (SELECT 1 FROM team_members WHERE team_id=? AND user_id=?)`, "$.\""+node+"\"", value, id, id, userID))
}
