package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hustorbit-backend/internal/competition"
)

type CompetitionChange struct {
	EditionID       string `json:"edition_id"`
	Action          string `json:"action"`
	PreviousVersion int    `json:"previous_version,omitempty"`
	Version         int    `json:"version"`
}

type competitionWrite struct {
	change     CompetitionChange
	edition    competition.Edition
	payload    string
	contentSHA string
}

type currentCompetition struct {
	competitionID string
	contentSHA    string
	status        string
	version       int
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func PreviewCompetitionImport(ctx context.Context, filename string, editions []competition.Edition, sourceCommit string) ([]CompetitionChange, error) {
	filename, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	writes, err := previewCatalog(ctx, filename, editions, sourceCommit)
	if err != nil {
		return nil, err
	}
	return competitionChanges(writes), nil
}

func previewCatalog(ctx context.Context, filename string, editions []competition.Edition, sourceCommit string) ([]competitionWrite, error) {
	if _, err := os.Stat(filename); errors.Is(err, os.ErrNotExist) {
		return planCompetitionImport(nil, editions)
	} else if err != nil {
		return nil, err
	}
	params := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	db, err := sql.Open("sqlite", sqliteURL(filename, params))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var exists bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE type = 'view' AND name = 'current_competition_editions'
	)`).Scan(&exists)
	if err != nil {
		return nil, err
	}
	if !exists {
		return planCompetitionImport(nil, editions)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return planAgainstCatalog(ctx, tx, editions, sourceCommit)
}

func (s *Store) ImportCompetitions(ctx context.Context, editions []competition.Edition, sourceCommit string) ([]CompetitionChange, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	writes, err := planAgainstCatalog(ctx, tx, editions, sourceCommit)
	if err != nil {
		return nil, err
	}
	for _, write := range writes {
		if write.change.Action == "unchanged" {
			continue
		}
		if err := write.apply(ctx, tx, sourceCommit); err != nil {
			return nil, fmt.Errorf("import %s: %w", write.edition.ID, err)
		}
	}
	if sourceCommit != "" {
		_, err := tx.ExecContext(ctx, `INSERT INTO competition_imports (source_commit, content_sha)
			VALUES (?, ?) ON CONFLICT (source_commit) DO NOTHING`, sourceCommit, catalogSHA(writes))
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return competitionChanges(writes), nil
}

func planAgainstCatalog(ctx context.Context, db queryer, editions []competition.Edition, sourceCommit string) ([]competitionWrite, error) {
	current, err := loadCurrentCompetitions(ctx, db)
	if err != nil {
		return nil, err
	}
	writes, err := planCompetitionImport(current, editions)
	if err != nil || sourceCommit == "" {
		return writes, err
	}
	var previousSHA string
	err = db.QueryRowContext(ctx, "SELECT content_sha FROM competition_imports WHERE source_commit = ?", sourceCommit).Scan(&previousSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return writes, nil
	}
	if err != nil {
		return nil, err
	}
	if previousSHA != catalogSHA(writes) {
		return nil, fmt.Errorf("competition data does not match the previous import of commit %s", sourceCommit)
	}
	for i := range writes {
		change := &writes[i].change
		version := current[change.EditionID].version
		change.Action, change.Version, change.PreviousVersion = "unchanged", version, version
	}
	return writes, nil
}

func catalogSHA(writes []competitionWrite) string {
	hashes := make([]string, 0, len(writes))
	for _, write := range writes {
		hashes = append(hashes, write.contentSHA)
	}
	slices.Sort(hashes)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(hashes, ""))))
}

func loadCurrentCompetitions(ctx context.Context, db queryer) (map[string]currentCompetition, error) {
	rows, err := db.QueryContext(ctx, `SELECT edition_id, competition_id, version, content_sha, publication_status
		FROM current_competition_editions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	current := make(map[string]currentCompetition)
	for rows.Next() {
		var id string
		var edition currentCompetition
		if err := rows.Scan(&id, &edition.competitionID, &edition.version, &edition.contentSHA, &edition.status); err != nil {
			return nil, err
		}
		current[id] = edition
	}
	return current, rows.Err()
}

func planCompetitionImport(current map[string]currentCompetition, editions []competition.Edition) ([]competitionWrite, error) {
	writes := make([]competitionWrite, 0, len(editions))
	seen := make(map[string]bool, len(editions))
	for _, edition := range editions {
		if seen[edition.ID] {
			return nil, fmt.Errorf("duplicate edition_id %q", edition.ID)
		}
		seen[edition.ID] = true
		previous, exists := current[edition.ID]
		if exists && previous.competitionID != edition.CompetitionID {
			return nil, fmt.Errorf("edition %q already belongs to competition %q", edition.ID, previous.competitionID)
		}
		payload, err := json.Marshal(edition)
		if err != nil {
			return nil, err
		}
		contentSHA := fmt.Sprintf("%x", sha256.Sum256(payload))
		change := CompetitionChange{EditionID: edition.ID, PreviousVersion: previous.version, Version: previous.version + 1}
		switch {
		case contentSHA == previous.contentSHA:
			change.Action, change.Version = "unchanged", previous.version
		case edition.PublicationStatus == "withdrawn" && previous.status != "withdrawn":
			change.Action = "withdraw"
		case exists:
			change.Action = "update"
		default:
			change.Action = "new"
		}
		writes = append(writes, competitionWrite{change: change, edition: edition, payload: string(payload), contentSHA: contentSHA})
	}
	return writes, nil
}

func (write competitionWrite) apply(ctx context.Context, tx *sql.Tx, sourceCommit string) error {
	if write.change.PreviousVersion == 0 {
		_, err := tx.ExecContext(ctx, "INSERT INTO competition_editions (edition_id, competition_id) VALUES (?, ?)",
			write.edition.ID, write.edition.CompetitionID)
		if err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO competition_edition_versions
		(edition_id, version, publication_status, content_sha, source_commit, payload)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?)`, write.edition.ID, write.change.Version,
		write.edition.PublicationStatus, write.contentSHA, sourceCommit, write.payload)
	return err
}

func competitionChanges(writes []competitionWrite) []CompetitionChange {
	changes := make([]CompetitionChange, 0, len(writes))
	for _, write := range writes {
		changes = append(changes, write.change)
	}
	return changes
}
