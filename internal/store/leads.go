package store

import (
	"context"
	"crypto/rand"
	"time"
)

type CompetitionLead struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	Reply       string    `json:"reply"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (s *Store) CreateCompetitionLead(ctx context.Context, userID int64, lead CompetitionLead) (CompetitionLead, error) {
	lead.ID = "lead_" + rand.Text()
	lead.Status = "pending"
	lead.CreatedAt = time.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO competition_leads(id,user_id,kind,title,url,description,created_at)
		VALUES (?,?,?,?,?,?,?)`, lead.ID, userID, lead.Kind, lead.Title, lead.URL, lead.Description, lead.CreatedAt.UnixMilli())
	return lead, err
}

func (s *Store) CompetitionLeads(ctx context.Context, userID int64) ([]CompetitionLead, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,title,url,description,status,reply,created_at
		FROM competition_leads WHERE (?=0 OR user_id=?) ORDER BY created_at DESC,id DESC`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CompetitionLead{}
	for rows.Next() {
		var lead CompetitionLead
		var at int64
		if err := rows.Scan(&lead.ID, &lead.Kind, &lead.Title, &lead.URL, &lead.Description, &lead.Status, &lead.Reply, &at); err != nil {
			return nil, err
		}
		lead.CreatedAt = time.UnixMilli(at)
		items = append(items, lead)
	}
	return items, rows.Err()
}
