package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestUpgradePreservesLegacyAccountAndProfile(t *testing.T) {
	ctx := t.Context()
	filename := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { legacy.Close() })
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE schema_migrations (
		name TEXT PRIMARY KEY NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_users.sql", "002_student_profiles.sql", "003_competitions.sql"} {
		if err := applyMigration(ctx, legacy, name); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("demo password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, "INSERT INTO users (id, username, password_hash) VALUES (42, 'demo', ?)", hash); err != nil {
		t.Fatal(err)
	}
	longNickname := "legacy-nickname-over-twenty"
	if _, err := legacy.ExecContext(ctx, "INSERT INTO users (username, password_hash) VALUES (?, ?)", longNickname, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO student_profiles
		(user_id, department, major, entry_year, target_recommendation_year, preferences_json, version, updated_at)
		VALUES (42, '计算机学院', '计算机科学与技术', 2025, 2029, '{"interests":["算法"]}', 3, 1780000000000)`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	user, err := db.Authenticate(ctx, "Demo", "demo password")
	if err != nil || user.ID != 42 || user.Username != "demo" || user.Key == "" || user.CreatedAt.Unix() <= 0 {
		t.Fatalf("legacy account after migration: %+v, %v", user, err)
	}
	if _, err := db.Authenticate(ctx, longNickname, "demo password"); err != nil {
		t.Fatalf("long legacy nickname could not authenticate: %v", err)
	}
	profile, err := db.Profile(ctx, user.ID)
	if err != nil || profile.Version != 3 || profile.Department != "计算机学院" ||
		len(profile.Interests) != 1 || profile.Interests[0] != "算法" {
		t.Fatalf("legacy profile after migration: %+v, %v", profile, err)
	}
	profile.Major = "软件工程"
	saved, err := db.SaveProfile(ctx, user.ID, profile.ProfileInput)
	if err != nil || saved.Version != 4 || saved.Major != "软件工程" {
		t.Fatalf("profile update after migration: %+v, %v", saved, err)
	}
	var previous string
	err = db.db.QueryRowContext(ctx, `SELECT json_extract(snapshot, '$.major') FROM student_profile_revisions
		WHERE user_id = ? AND version = 3`, user.ID).Scan(&previous)
	if err != nil || previous != "计算机科学与技术" {
		t.Fatalf("missing previous profile: %q, %v", previous, err)
	}
}
