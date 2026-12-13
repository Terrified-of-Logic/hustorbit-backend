package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type AIChatTurn struct {
	MessageID string
	Question  string
	Reply     string
	Sources   json.RawMessage
	CreatedAt time.Time
}

type AIChatSession struct {
	SessionID string    `json:"sessionId"`
	Title     string    `json:"title"`
	Turns     int       `json:"turns"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// AppendAIChatTurn stores one completed exchange. A retried message keeps the
// first stored answer instead of duplicating the turn.
func (s *Store) AppendAIChatTurn(ctx context.Context, userID int64, sessionID, messageID, question, reply string,
	sources []byte, consentVersion int64, now time.Time,
) error {
	if len(sources) == 0 {
		sources = []byte("[]")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ai_chat_turns
		(user_id, session_id, message_id, question, reply, sources, consent_version, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, session_id, message_id) DO NOTHING`,
		userID, sessionID, messageID, question, reply, string(sources), consentVersion, now.UnixMilli())
	return err
}

// AIChatTurns returns the newest turns recorded under one consent version,
// oldest first, so they can be replayed to the model.
func (s *Store) AIChatTurns(ctx context.Context, userID int64, sessionID string, consentVersion int64, limit int) ([]AIChatTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT message_id, question, reply, sources, created_at
		FROM ai_chat_turns
		WHERE user_id = ? AND session_id = ? AND consent_version = ?
		ORDER BY seq DESC LIMIT ?`, userID, sessionID, consentVersion, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAIChatTurns(rows)
}

// AIChatMessages returns recent turns for display, including turns recorded
// before a consent change. The caller scopes the session to its owner.
func (s *Store) AIChatMessages(ctx context.Context, userID int64, sessionID string, limit int) ([]AIChatTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT message_id, question, reply, sources, created_at
		FROM ai_chat_turns
		WHERE user_id = ? AND session_id = ?
		ORDER BY seq DESC LIMIT ?`, userID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAIChatTurns(rows)
}

func scanAIChatTurns(rows *sql.Rows) ([]AIChatTurn, error) {
	items := []AIChatTurn{}
	for rows.Next() {
		var item AIChatTurn
		var sources []byte
		var createdAt int64
		if err := rows.Scan(&item.MessageID, &item.Question, &item.Reply, &sources, &createdAt); err != nil {
			return nil, err
		}
		item.Sources = json.RawMessage(sources)
		item.CreatedAt = time.UnixMilli(createdAt)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
		items[left], items[right] = items[right], items[left]
	}
	return items, nil
}

// SetAIChatSessionTitle stores the model-generated short title for a session.
func (s *Store) SetAIChatSessionTitle(ctx context.Context, userID int64, sessionID, title string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ai_chat_session_titles (user_id, session_id, title, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, session_id) DO UPDATE SET title = excluded.title, updated_at = excluded.updated_at`,
		userID, sessionID, title, now.UnixMilli())
	return err
}

// AIChatSessions lists the user's sessions by most recent activity. The title
// is the model-generated one when present, otherwise the first question.
func (s *Store) AIChatSessions(ctx context.Context, userID int64, limit int) ([]AIChatSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.session_id, COUNT(*), MIN(t.created_at), MAX(t.created_at),
		COALESCE(
			(SELECT titles.title FROM ai_chat_session_titles AS titles
				WHERE titles.user_id = t.user_id AND titles.session_id = t.session_id),
			(SELECT first.question FROM ai_chat_turns AS first
				WHERE first.user_id = t.user_id AND first.session_id = t.session_id
				ORDER BY first.seq LIMIT 1))
		FROM ai_chat_turns AS t
		WHERE t.user_id = ?
		GROUP BY t.session_id
		ORDER BY MAX(t.seq) DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AIChatSession{}
	for rows.Next() {
		var item AIChatSession
		var createdAt, updatedAt int64
		if err := rows.Scan(&item.SessionID, &item.Turns, &createdAt, &updatedAt, &item.Title); err != nil {
			return nil, err
		}
		item.CreatedAt = time.UnixMilli(createdAt)
		item.UpdatedAt = time.UnixMilli(updatedAt)
		items = append(items, item)
	}
	return items, rows.Err()
}

// DeleteAIChatSession removes stored turns together with extraction work that
// was queued from the same session.
func (s *Store) DeleteAIChatSession(ctx context.Context, userID int64, sessionID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_chat_turns WHERE user_id = ? AND session_id = ?`, userID, sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_extraction_jobs WHERE user_id = ? AND session_id = ?`, userID, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}
