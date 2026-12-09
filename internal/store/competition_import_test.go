package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hustorbit-backend/internal/competition"
)

func TestCompetitionImportsPreservePublishedVersions(t *testing.T) {
	ctx := t.Context()
	filename := filepath.Join(t.TempDir(), "preview db.sqlite")
	original := competition.Edition{ID: "contest-2026", CompetitionID: "contest", Name: "Official contest", PublicationStatus: "published"}
	editions := []competition.Edition{original}
	changes, err := PreviewCompetitionImport(ctx, filename, editions, "initial")
	if err != nil || len(changes) != 1 || changes[0].Action != "new" {
		t.Fatalf("preview = %v, %v", changes, err)
	}
	if _, err := os.Stat(filename); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview created the database or stat failed: %v", err)
	}

	db, err := Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	publish := func(edition competition.Edition, commit, action string, version int) {
		t.Helper()
		batch := []competition.Edition{edition}
		changes, err := PreviewCompetitionImport(ctx, filename, batch, commit)
		if err != nil || len(changes) != 1 || changes[0].Action != action || changes[0].Version != version {
			t.Fatalf("preview %s = %v, %v", commit, changes, err)
		}
		actual, err := db.ImportCompetitions(ctx, batch, commit)
		if err != nil || len(actual) != 1 || actual[0] != changes[0] {
			t.Fatalf("import %s = %v, %v, want %v", commit, actual, err, changes)
		}
	}
	publish(original, "initial", "new", 1)
	publish(original, "initial", "unchanged", 1)
	update := original
	update.Name = "Corrected contest"
	publish(update, "correction", "update", 2)
	publish(original, "initial", "unchanged", 2)
	if _, err := db.ImportCompetitions(ctx, []competition.Edition{update}, "initial"); err == nil {
		t.Fatal("modified data with an applied commit was accepted")
	}
	edition, err := db.Competition(ctx, original.ID)
	if err != nil || edition.Version != 2 || edition.Name != update.Name || edition.SourceCommit != "correction" {
		t.Fatalf("published edition = %+v, %v", edition, err)
	}
	update.PublicationStatus = "withdrawn"
	publish(update, "withdrawal", "withdraw", 3)
	if _, err := db.Competition(ctx, original.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("withdrawn edition is visible: %v", err)
	}
	var history int
	if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM competition_edition_versions").Scan(&history); err != nil || history != 3 {
		t.Fatalf("history count = %d, %v", history, err)
	}
}
