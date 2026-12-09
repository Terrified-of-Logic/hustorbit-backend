package store

import (
	"context"
	"database/sql"
	"time"
)

func (s *Store) Favorites(ctx context.Context, userID int64) ([]PublishedCompetition, error) {
	return s.listCompetitions(ctx, publishedCompetitionQuery+` AND edition_id IN (
		SELECT edition_id FROM competition_favorites WHERE user_id = ?
	) ORDER BY (
		SELECT created_at FROM competition_favorites f
		WHERE f.user_id = ? AND f.edition_id = current_competition_editions.edition_id
	) DESC, edition_id`, userID, userID)
}

func (s *Store) SetFavorite(ctx context.Context, userID int64, editionID string, favorite bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists bool
	if favorite {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM current_competition_editions
			WHERE edition_id = ? AND publication_status IN ('published', 'cancelled'))`, editionID).Scan(&exists)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM competition_editions WHERE edition_id = ?)`,
			editionID).Scan(&exists)
	}
	if err != nil {
		return err
	}
	if !exists {
		return sql.ErrNoRows
	}
	if favorite {
		_, err = tx.ExecContext(ctx, `INSERT INTO competition_favorites (user_id, edition_id, created_at)
			VALUES (?, ?, ?) ON CONFLICT (user_id, edition_id) DO NOTHING`, userID, editionID, time.Now().UnixMilli())
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM competition_favorites WHERE user_id = ? AND edition_id = ?`,
			userID, editionID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
