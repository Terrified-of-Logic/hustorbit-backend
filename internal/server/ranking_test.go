package server

import (
	"path/filepath"
	"testing"
	"time"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

func TestAcademicRankingConsent(t *testing.T) {
	db, _ := openContractServer(t, filepath.Join(t.TempDir(), "ranking.db"))
	ctx := t.Context()
	user, err := db.CreateUser(ctx, "测试授权", "Test-1234-pass")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveManualCourse(ctx, user.ID, store.ManualCourse{Name: "机器学习", Credits: 2, Term: "2026-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveGrade(ctx, user.ID, "", academic.GradeInput{Name: "结构设计", Score: 90, Credits: 3, Term: "2026-1"}); err != nil {
		t.Fatal(err)
	}
	a := api{store: db}
	now := time.Now()
	for _, tc := range []struct{ enabled, courses, grades bool }{
		{true, false, false}, {true, true, false}, {true, false, true}, {true, true, true}, {false, true, true}, {true, false, false},
	} {
		if _, err := db.SaveAISettings(ctx, user.ID, store.AIConsent{ShareCourses: tc.courses, ShareGrades: tc.grades}, &tc.enabled, nil, nil); err != nil {
			t.Fatal(err)
		}
		r, err := a.newRanking(ctx, user.ID, store.Profile{}, recognitionScope{}, now)
		if err != nil {
			t.Fatal(err)
		}
		for topic, want := range map[string]bool{"机器学习": tc.courses, "结构设计": tc.grades} {
			item := competitionItem{}
			r.apply(competition.Edition{Topics: []string{topic}}, &item, "", now)
			if !tc.enabled {
				if item.FitCoverage != nil || item.Fit != nil || item.Reason != "" {
					t.Fatal(item)
				}
			} else if item.FitCoverage == nil || (*item.FitCoverage > 0) != want {
				t.Fatalf("unexpected coverage for %s with %+v: %+v", topic, tc, item)
			}
		}
	}
}
