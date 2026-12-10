package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestProfileExtractionRecoversExpiredLease(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "profile-queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, err := db.CreateUser(ctx, "queue test", "123456")
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	settings, err := db.SaveAISettings(ctx, user.ID, AIConsent{}, nil, &allow, new(bool))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueueProfileExtraction(ctx, user.ID, settings.Version, "session", "message", "每周 5 小时"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	first, err := db.ClaimProfileExtraction(ctx, now)
	if err != nil || first.Attempt != 1 {
		t.Fatalf("initial claim = %+v, %v", first, err)
	}
	if _, err := db.ClaimProfileExtraction(ctx, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active lease was claimed again: %v", err)
	}
	regained, err := db.ClaimProfileExtraction(ctx, now.Add(extractionLease))
	if err != nil || regained.ID != first.ID || regained.Attempt != 2 {
		t.Fatalf("expired lease was not recovered: %+v, %v", regained, err)
	}
	oldResult := []ExtractedPreference{{Field: "weeklyHours", Op: OpSet, Scope: ScopeProfile, Delta: json.RawMessage(`10`)}}
	if err := db.FinishProfileExtraction(ctx, first, oldResult, nil); err != nil {
		t.Fatal(err)
	}
	if stale, err := db.ProfileCandidates(ctx, user.ID); err != nil || len(stale) != 0 {
		t.Fatalf("stale attempt wrote candidates: %+v, %v", stale, err)
	}
	if err := db.FailProfileExtraction(ctx, regained, true, now.Add(extractionLease)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimProfileExtraction(ctx, now.Add(extractionLease)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("retry ignored backoff: %v", err)
	}
	last, err := db.ClaimProfileExtraction(ctx, now.Add(extractionLease+10*time.Second))
	if err != nil || last.ID != first.ID || last.Attempt != maxExtractionAttempts {
		t.Fatalf("retry not claimed: %+v, %v", last, err)
	}
	if err := db.FailProfileExtraction(ctx, last, true, now.Add(extractionLease+10*time.Second)); err != nil {
		t.Fatal(err)
	}
	var status string
	var message sql.NullString
	if err := db.db.QueryRowContext(ctx, `SELECT status, message FROM profile_extraction_jobs WHERE id = ?`, last.ID).
		Scan(&status, &message); err != nil || status != "failed" || message.Valid {
		t.Fatalf("terminal failure retained message or wrong status: %q, %t, %v", status, message.Valid, err)
	}
}

func TestExtractionMigrationPreservesExistingConsent(t *testing.T) {
	ctx := t.Context()
	filename := filepath.Join(t.TempDir(), "existing-ai.db")
	legacy, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "009_profile_extraction.sql" {
			break
		}
		if err := applyMigration(ctx, legacy, entry.Name()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, account_key) VALUES
		    (42, 'legacy', 'fixture', 'acc_fixture'), (43, 'untouched', 'fixture', 'acc_untouched');
		INSERT INTO ai_consent VALUES (42, 1, 0, 1, 0, 0, 4)`); err != nil {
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
	settings, err := db.AISettings(ctx, 42)
	want := AISettings{Consent: AIConsent{ShareProfile: true, ShareGrades: true}, Version: 4}
	if err != nil || settings != want {
		t.Fatalf("existing consent changed during migration: %+v, %v", settings, err)
	}
	untouched, err := db.AISettings(ctx, 43)
	defaults := AISettings{Consent: AIConsent{ShareProfile: true, ExtractProfile: true, AutoApplyProfile: true}, Personalization: true, Version: 1}
	if err != nil || untouched != defaults {
		t.Fatalf("missing settings were not initialized: %+v, %v", untouched, err)
	}
}
