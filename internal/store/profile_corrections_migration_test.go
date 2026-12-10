package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestProfileCorrectionsMigrationPreservesCandidates(t *testing.T) {
	ctx := t.Context()
	filename := filepath.Join(t.TempDir(), "legacy-candidates.db")
	legacy, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "015_profile_corrections.sql" {
			break
		}
		if err := applyMigration(ctx, legacy, entry.Name()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, account_key) VALUES (7, 'legacy', 'fixture', 'acc_fixture');
		INSERT INTO ai_consent VALUES (7, 1, 0, 1, 0, 0, 4, 1);
		INSERT INTO student_profiles (user_id, department, major, entry_year, target_recommendation_year, preferences_json, version, updated_at)
			VALUES (7, '物理学院', '物理学', 2025, 2029, '{"interests":["数模"]}', 3, 1780000000000);
		INSERT INTO profile_extraction_jobs (id, user_id, session_id, message_id, base_profile_version, status, attempts, available_at)
			VALUES ('job', 7, 's', 'm', 3, 'done', 1, 0);
		INSERT INTO profile_candidates (id, job_id, field, value_json, created_at, status)
			VALUES ('cand', 'job', 'interests', '["数模","算法"]', 1780000000000, 'pending'),
			       ('done', 'job', 'teamPreference', '"solo"', 1780000000000, 'accepted')`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := db.ProfileCandidates(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "cand" || items[0].Op != "set" || items[0].Scope != "profile" ||
		string(items[0].Value) != `["数模","算法"]` || string(items[0].Delta) != `["数模","算法"]` ||
		string(items[0].Previous) != "null" || items[0].BaseProfileVersion != 3 || items[0].SourceMessageID != "m" {
		t.Fatalf("legacy pending candidate lost: %+v", items)
	}
	profile, err := db.AcceptProfileCandidate(ctx, 7, "cand")
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.Interests) != 2 || profile.FieldMeta["interests"].Source != "ai" {
		t.Fatalf("legacy candidate no longer accepts: %+v", profile)
	}
	var status string
	if err := db.db.QueryRowContext(ctx, `SELECT status FROM profile_candidates WHERE id = 'done'`).Scan(&status); err != nil || status != "accepted" {
		t.Fatalf("accepted history changed: %q %v", status, err)
	}
}
