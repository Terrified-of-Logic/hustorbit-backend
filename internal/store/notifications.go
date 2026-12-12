package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"time"

	"hustorbit-backend/internal/competition"
)

var NotificationKinds = [...]string{"favorite_deadline_soon", "deadline_changed", "recognition_changed", "task_due"}

type NotificationEvent struct {
	EventType string  `json:"eventType"`
	EventID   string  `json:"eventId"`
	Version   string  `json:"version"`
	TargetID  string  `json:"targetId"`
	Title     string  `json:"title"`
	DueDate   *string `json:"dueDate"`
}

type Notification struct {
	NotificationEvent
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Read      bool      `json:"read"`
}

type Watch struct {
	Edition      competition.Edition
	Prior        *competition.Edition
	Acknowledged *competition.Edition
	Tasks        []PlanTask
}

func (s *Store) NotificationWatches(ctx context.Context, userID int64) ([]Watch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT current.payload, prior.payload, baseline.payload, COALESCE(plan.tasks,'[]')
		FROM current_competition_editions current
		LEFT JOIN competition_favorites favorite ON favorite.edition_id=current.edition_id AND favorite.user_id=?
		LEFT JOIN competition_plans plan ON plan.edition_id=current.edition_id AND plan.user_id=?
		LEFT JOIN competition_edition_versions revision ON revision.edition_id=current.edition_id AND revision.version=current.version
		LEFT JOIN competition_edition_versions prior ON prior.edition_id=current.edition_id AND prior.version=current.version-1
			AND favorite.edition_id IS NOT NULL AND unixepoch(revision.imported_at)>=favorite.created_at/1000
		LEFT JOIN competition_edition_versions baseline ON baseline.edition_id=current.edition_id AND baseline.version=plan.acknowledged_version
		WHERE favorite.user_id IS NOT NULL AND current.publication_status <> 'withdrawn'
		ORDER BY current.edition_id`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Watch{}
	for rows.Next() {
		var item Watch
		var payload, tasks []byte
		var previous, baseline sql.NullString
		if err := rows.Scan(&payload, &previous, &baseline, &tasks); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &item.Edition); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(tasks, &item.Tasks); err != nil {
			return nil, err
		}
		if previous.Valid {
			item.Prior = new(competition.Edition)
			if err := json.Unmarshal([]byte(previous.String), item.Prior); err != nil {
				return nil, err
			}
		}
		if baseline.Valid {
			item.Acknowledged = new(competition.Edition)
			if err := json.Unmarshal([]byte(baseline.String), item.Acknowledged); err != nil {
				return nil, err
			}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SaveNotificationEvents(ctx context.Context, userID int64, events []NotificationEvent) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for _, event := range events {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notifications(id,user_id,event_type,event_id,version,target_id,title,due_date,created_at)
			SELECT ?,?,?,?,?,?,?,?,? WHERE COALESCE((SELECT enabled FROM notification_preferences WHERE user_id=? AND event_type=?),1)=1
			ON CONFLICT(user_id,event_type,event_id,version) DO NOTHING`,
			"nt_"+rand.Text(), userID, event.EventType, event.EventID, event.Version, event.TargetID, event.Title, event.DueDate, now, userID, event.EventType); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Notifications(ctx context.Context, userID int64, afterAt int64, afterID string, limit int) ([]Notification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,event_type,event_id,version,target_id,title,due_date,created_at,read_at IS NOT NULL
		FROM notifications WHERE user_id=? AND (?='' OR (created_at,id)<(?,?)) ORDER BY created_at DESC,id DESC LIMIT ?`,
		userID, afterID, afterAt, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Notification{}
	for rows.Next() {
		var item Notification
		var at int64
		if err := rows.Scan(&item.ID, &item.EventType, &item.EventID, &item.Version, &item.TargetID, &item.Title, &item.DueDate, &at, &item.Read); err != nil {
			return nil, err
		}
		item.CreatedAt = time.UnixMilli(at)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ReadNotifications(ctx context.Context, userID int64, id string) error {
	at := time.Now().UnixMilli()
	if id == "" {
		_, err := s.db.ExecContext(ctx, "UPDATE notifications SET read_at=? WHERE user_id=? AND read_at IS NULL", at, userID)
		return err
	}
	return requireAffected(s.db.ExecContext(ctx, "UPDATE notifications SET read_at=COALESCE(read_at,?) WHERE user_id=? AND id=?", at, userID, id))
}

func (s *Store) NotificationPreferences(ctx context.Context, userID int64) (map[string]bool, error) {
	items := map[string]bool{}
	for _, kind := range NotificationKinds {
		items[kind] = true
	}
	rows, err := s.db.QueryContext(ctx, "SELECT event_type,enabled FROM notification_preferences WHERE user_id=?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var enabled bool
		if err := rows.Scan(&key, &enabled); err != nil {
			return nil, err
		}
		items[key] = enabled
	}
	return items, rows.Err()
}

func (s *Store) SaveNotificationPreferences(ctx context.Context, userID int64, items map[string]bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for key, value := range items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_preferences(user_id,event_type,enabled) VALUES(?,?,?)
			ON CONFLICT(user_id,event_type) DO UPDATE SET enabled=excluded.enabled`, userID, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) HiddenRecommendations(ctx context.Context, userID int64) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM hidden_recommendations WHERE user_id=?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		items[id] = true
	}
	return items, rows.Err()
}

func (s *Store) HideRecommendation(ctx context.Context, userID int64, id string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO hidden_recommendations(user_id,id) VALUES (?,?) ON CONFLICT DO NOTHING", userID, id)
	return err
}

// HiddenRecommendationIDs lists hidden cards oldest first, so the client can offer a restore list.
func (s *Store) HiddenRecommendationIDs(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id FROM hidden_recommendations WHERE user_id=? ORDER BY rowid", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		items = append(items, id)
	}
	return items, rows.Err()
}

func (s *Store) RestoreRecommendation(ctx context.Context, userID int64, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM hidden_recommendations WHERE user_id=? AND id=?", userID, id)
	return err
}

func (s *Store) NotificationSubscribers(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT user_id FROM competition_favorites ORDER BY user_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		items = append(items, id)
	}
	return items, rows.Err()
}
