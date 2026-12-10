package store

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"hustorbit-backend/internal/competition"
)

// TestWeekHoursOverrideIsScopedToItsWeek checks that a one-week override changes
// this week's planning only: the long-term profile keeps its value, the plan
// assumptions follow the override, and the override stops applying next week.
func TestWeekHoursOverrideIsScopedToItsWeek(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "week-hours.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, err := db.CreateUser(ctx, "week hours", "123456")
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	settings, err := db.SaveAISettings(ctx, user.ID, AIConsent{}, nil, &allow, new(bool))
	if err != nil {
		t.Fatal(err)
	}
	cohort := 2029
	if _, err := db.SaveProfile(ctx, user.ID, ProfileInput{Department: "物理学院", Major: "物理学",
		EntryYear: 2025, TargetRecommendationYear: &cohort,
		ProfilePreferences: ProfilePreferences{WeeklyHours: new(float64)}}); err != nil {
		t.Fatal(err)
	}
	edition := competition.Edition{SchemaVersion: 1, ID: "week-contest-2026", CompetitionID: "week-contest",
		Name: "周投入赛", Label: "2026 年", Level: "national", PublicationStatus: "published", TeamMode: "team",
		VerifiedOn: time.Now().Format(time.DateOnly),
		Sources:    []competition.Source{{ID: "official", Title: "公告", Publisher: "主办方", URL: "https://example.edu/week"}},
		Windows: []competition.Window{{ID: "entry", Stage: "报名", Scope: "national", Verification: "verified", Entry: true,
			SourceID: "official", OpensAt: time.Now().AddDate(0, 0, -1).Format(time.DateOnly),
			ClosesAt: time.Now().AddDate(0, 0, 30).Format(time.DateOnly)}},
	}
	if _, err := db.ImportCompetitions(ctx, []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if err := db.QueueProfileExtraction(ctx, user.ID, settings.Version, "session", "message", "这周只能拿两小时"); err != nil {
		t.Fatal(err)
	}
	job, err := db.ClaimProfileExtraction(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	items := []ExtractedPreference{
		{Field: "weeklyHours", Op: OpSet, Scope: ScopeWeek, Delta: json.RawMessage(`2`)},
		{Field: "weeklyHours", Op: OpSet, Scope: ScopeProfile, Delta: json.RawMessage(`12`)},
	}
	if err := db.FinishProfileExtraction(ctx, job, items, []ExtractedClarification{
		{Question: "要把每周投入改成 2 小时，还是只改这周？", Fields: []string{"weeklyHours"}},
	}); err != nil {
		t.Fatal(err)
	}
	candidates, err := db.ProfileCandidates(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	var week, longTerm ProfileCandidate
	for _, item := range candidates {
		switch item.Scope {
		case ScopeWeek:
			week = item
		case ScopeProfile:
			longTerm = item
		}
	}
	if week.ID == "" || week.WeekStart == nil || string(week.Value) != `2` || string(week.Previous) != `0` {
		t.Fatalf("week candidate: %+v", week)
	}
	if longTerm.ID == "" || longTerm.WeekStart != nil || string(longTerm.Value) != `12` || string(longTerm.Previous) != `0` {
		t.Fatalf("long-term candidate: %+v", longTerm)
	}
	questions, err := db.ProfileClarifications(ctx, user.ID)
	if err != nil || len(questions) != 1 || questions[0].Question == "" || len(questions[0].Fields) != 1 {
		t.Fatalf("clarifications: %+v, %v", questions, err)
	}

	// Accepting the one-week override leaves the long-term field untouched.
	if _, err := db.AcceptProfileCandidate(ctx, user.ID, week.ID); err != nil {
		t.Fatal(err)
	}
	profile, err := db.Profile(ctx, user.ID)
	if err != nil || profile.WeeklyHours == nil || *profile.WeeklyHours != 0 {
		t.Fatalf("week override changed the long-term profile: %+v, %v", profile.WeeklyHours, err)
	}
	hours, err := db.EffectiveWeeklyHours(ctx, user.ID, now)
	if err != nil || hours == nil || *hours != 2 {
		t.Fatalf("effective hours this week: %+v, %v", hours, err)
	}
	plan, err := db.Plan(ctx, user.ID, edition.ID)
	if err != nil || plan.WeeklyHours == nil || *plan.WeeklyHours != 2 {
		t.Fatalf("plan assumptions ignored the week override: %+v, %v", plan.WeeklyHours, err)
	}
	// The override belongs to its Monday; a later week falls back to the profile.
	later, err := db.EffectiveWeeklyHours(ctx, user.ID, now.AddDate(0, 0, 7))
	if err != nil || later == nil || *later != 0 {
		t.Fatalf("override leaked into next week: %+v, %v", later, err)
	}
	// The long-term candidate still applies: the week override did not bump the
	// field version it was queued against.
	if _, err := db.AcceptProfileCandidate(ctx, user.ID, longTerm.ID); err != nil {
		t.Fatal(err)
	}
	profile, err = db.Profile(ctx, user.ID)
	if err != nil || profile.WeeklyHours == nil || *profile.WeeklyHours != 12 {
		t.Fatalf("long-term candidate did not apply: %+v, %v", profile.WeeklyHours, err)
	}
	if err := db.DismissProfileClarification(ctx, user.ID, questions[0].ID); err != nil {
		t.Fatal(err)
	}
	if left, err := db.ProfileClarifications(ctx, user.ID); err != nil || len(left) != 0 {
		t.Fatalf("clarification was not dismissed: %+v, %v", left, err)
	}
}
