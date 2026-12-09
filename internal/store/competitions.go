package store

import (
	"context"
	"encoding/json"

	"hustorbit-backend/internal/competition"
)

type PublishedCompetition struct {
	competition.Edition
	Version      int    `json:"version"`
	SourceCommit string `json:"source_commit,omitempty"`
}

const publishedCompetitionQuery = `SELECT payload, version, COALESCE(source_commit, '')
	FROM current_competition_editions WHERE publication_status IN ('published', 'cancelled')`

func (s *Store) Competitions(ctx context.Context) ([]PublishedCompetition, error) {
	return s.listCompetitions(ctx, publishedCompetitionQuery)
}

func (s *Store) CompetitionFamily(ctx context.Context, editionID string) ([]PublishedCompetition, error) {
	return s.listCompetitions(ctx, publishedCompetitionQuery+` AND competition_id = (
		SELECT competition_id FROM competition_editions WHERE edition_id = ?
	)`, editionID)
}

func (s *Store) listCompetitions(ctx context.Context, query string, args ...any) ([]PublishedCompetition, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	editions := make([]PublishedCompetition, 0)
	for rows.Next() {
		edition, err := scanCompetition(rows)
		if err != nil {
			return nil, err
		}
		editions = append(editions, edition)
	}
	return editions, rows.Err()
}

func (s *Store) Competition(ctx context.Context, id string) (PublishedCompetition, error) {
	return scanCompetition(s.db.QueryRowContext(ctx, publishedCompetitionQuery+" AND edition_id = ?", id))
}

func scanCompetition(row interface{ Scan(...any) error }) (PublishedCompetition, error) {
	var edition PublishedCompetition
	var payload string
	if err := row.Scan(&payload, &edition.Version, &edition.SourceCommit); err != nil {
		return edition, err
	}
	return edition, json.Unmarshal([]byte(payload), &edition.Edition)
}
