package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

func TestAICourseSummaryIncludesManualCoursesWithoutBingyan(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ai-courses.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret},
		slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	alice := bodyAs[testAuthResult](t, call(t, srv.Handler, "POST", "/api/v1/auth/register",
		`{"nickname":"课程甲","password":"abcdef"}`, "", 201))
	call(t, srv.Handler, "POST", "/api/v1/courses/manual",
		`{"name":"线性代数","term":"20261","credits":2,"category":"必修","courseCode":"MATH-TEST"}`, alice.Token, 200)

	user, err := db.UserByKey(t.Context(), alice.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := srv.api.aiCourses(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "线性代数") || !strings.Contains(text, `"source":"manual"`) ||
		!strings.Contains(text, `"bingyanConnected":false`) || strings.Contains(text, "not_connected") {
		t.Fatalf("unexpected unconnected course summary: %s", text)
	}
}
