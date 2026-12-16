package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAdminOverviewBeijingDays(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "overview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// UTC afternoon is the next calendar day in Beijing. Exercise both timestamp units.
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -29)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO competition_editions (competition_id,edition_id) VALUES ('contest','winter')`)
	exec(`INSERT INTO competition_edition_versions (edition_id,version,publication_status,content_sha,payload)
        VALUES ('winter',1,'published','initial','{"name":"冬季赛"}')`)
	for i, at := range []time.Time{start.Add(-time.Millisecond), start, now.Add(-time.Millisecond), now} {
		exec(`INSERT INTO users(id,account_key,username,password_hash,created_at) VALUES (?, 'acc_'||?, 'nick_'||?, X'00', ?)`, i+1, i, i, at.Unix())
		exec(`INSERT INTO ai_chat_turns(user_id,session_id,message_id,question,reply,consent_version,created_at)
            VALUES (?, 's','m','q','r',1,?)`, i+1, at.UnixMilli())
		exec(`INSERT INTO competition_favorites(user_id,edition_id,created_at) VALUES (?, 'winter', ?)`, i+1, at.UnixMilli())
	}
	result, err := db.AdminOverview(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.Users != 4 || result.Favorites != 4 || result.Turns != 4 || len(result.Popular) != 1 || result.Popular[0].Favorites != 4 || len(result.Trend) != 30 {
		t.Fatalf("overview: %+v", result)
	}
	for i, day := range result.Trend {
		expected := AdminDay{Date: time.Date(2026, 11, 17+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)}
		if i == 0 || i >= 28 {
			expected.Users, expected.Turns, expected.Favorites = 1, 1, 1
		}
		if day != expected {
			t.Fatalf("day %d: got %+v, want %+v", i, day, expected)
		}
	}
	exec(`INSERT INTO competition_edition_versions (edition_id,version,publication_status,content_sha,payload)
        VALUES ('winter',2,'withdrawn','removed','{"name":"冬季赛"}')`)
	result, err = db.AdminOverview(ctx, now)
	if err != nil || result.Favorites != 4 || result.Competitions != 0 || len(result.Popular) != 0 {
		t.Fatalf("withdrawn entry: %+v, %v", result, err)
	}
}
