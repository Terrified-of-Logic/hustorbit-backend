package server

import (
	"path/filepath"
	"testing"
	"time"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/recommend"
)

func fitEdition(now time.Time, id string, topics []string, teamMode string, grades []string, recognized bool) competition.Edition {
	edition := competition.Edition{SchemaVersion: 1, ID: id, CompetitionID: id, Name: id, Label: "2026 年",
		Level: "national", PublicationStatus: "published", TeamMode: teamMode, VerifiedOn: now.Format(time.DateOnly),
		Topics: topics, EligibleGrades: grades,
		Sources: []competition.Source{{ID: "official", Title: "官方公告", Publisher: "主办方", URL: "https://example.edu/" + id}},
		Windows: []competition.Window{{ID: "entry", Stage: "校内报名", Scope: "campus", Verification: "verified", Entry: true, SourceID: "official",
			OpensAt: now.AddDate(0, 0, -1).Format(time.DateOnly), ClosesAt: now.AddDate(0, 0, 40).Format(time.DateOnly)}},
	}
	if recognized {
		edition.Recognitions = []competition.Recognition{{ID: "rule", College: pilotCollege, Cohort: 2027, Status: "listed",
			PublishedYear: 2026, Clause: competition.RecognitionClause{SourceID: "official", Section: "第二条"}}}
	}
	return edition
}

type fitCard struct {
	ID       string   `json:"id"`
	Reason   string   `json:"reason"`
	Fit      *int     `json:"fit"`
	Unknowns []string `json:"unknowns"`
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestHomeCompetitionFit(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "fit.db"))
	now := time.Now().In(beijing)
	all := []string{"大一", "大二", "大三", "大四"}
	editions := []competition.Edition{
		fitEdition(now, "solo-contest-2026", []string{"超算"}, "individual", all, true),
		fitEdition(now, "team-contest-2026", []string{"超算"}, "team", all, true),
		fitEdition(now, "hpc-contest-2026", []string{"高性能计算"}, "team", all, true),
		fitEdition(now, "recognized-contest-2026", []string{"超算"}, "team", all, true),
		fitEdition(now, "unrelated-contest-2026", []string{"数学建模"}, "team", all, false),
		fitEdition(now, "unknown-contest-2026", nil, "unknown", nil, false),
		fitEdition(now, "senior-contest-2026", []string{"超算"}, "team", []string{"大三", "大四"}, false),
	}
	editions[3].Recognitions[0].Majors = []string{"物理学"}
	editions[4].Recognitions = []competition.Recognition{{
		ID: "other-major", College: pilotCollege, Majors: []string{"应用物理学"}, Cohort: 2027, Status: "listed",
		Clause: competition.RecognitionClause{SourceID: "official", Section: "第二条"},
	}}
	editions[6].Recognitions = editions[0].Recognitions
	if _, err := db.ImportCompetitions(t.Context(), editions, ""); err != nil {
		t.Fatal(err)
	}
	token := plannerToken(t, handler, "合适度学生")
	profile := func(intent string) string {
		return `{"college":"` + pilotCollege + `","major":"物理学","enrollmentYear":2026,"grade":"大一","targetCohort":2027,` +
			`"interests":["HPC"],"weeklyHours":8,"teamPreference":"单人参赛","recommendationIntent":` + intent + `}`
	}
	call(t, handler, "PUT", "/api/v1/profile", profile("true"), token, 200)

	cards := func() []fitCard {
		t.Helper()
		return bodyAs[struct{ Cards []fitCard }](t, call(t, handler, "GET", "/api/v1/home", "", token, 200)).Cards
	}
	byID := func() map[string]fitCard {
		t.Helper()
		items := map[string]fitCard{}
		for _, card := range cards() {
			items[card.ID] = card
		}
		return items
	}
	// Home only recommends recognized contests the student can enter.
	first := byID()
	if len(first) != 4 {
		t.Fatalf("home should show the four best cards: %+v", first)
	}
	for _, id := range []string{"senior-contest-2026", "unrelated-contest-2026", "unknown-contest-2026"} {
		if _, shown := first["competition:"+id]; shown {
			t.Fatalf("out-of-scope contest was recommended: %s", id)
		}
	}
	solo, team := first["competition:solo-contest-2026"], first["competition:team-contest-2026"]
	hpc, recognized := first["competition:hpc-contest-2026"], first["competition:recognized-contest-2026"]
	if solo.Fit == nil || team.Fit == nil || hpc.Fit == nil || recognized.Fit == nil {
		t.Fatalf("personalized cards must carry a fit: %+v %+v %+v %+v", solo, team, hpc, recognized)
	}
	// HPC folds onto 超算, and the solo preference moves a team contest down.
	if hpc.Reason != "匹配超算兴趣，本院推免细则列明，获奖后按条件认定，但你偏好单人，这场需要组队" || *hpc.Fit != *team.Fit {
		t.Fatalf("alias or team preference not applied: hpc=%+v team=%+v", hpc, team)
	}
	if solo.Reason != "匹配超算兴趣，本院推免细则列明，获奖后按条件认定，个人参赛，符合你的偏好" || *solo.Fit <= *team.Fit {
		t.Fatalf("solo contest did not outrank the team contest: %+v vs %+v", solo, team)
	}
	if recognized.Reason != "匹配超算兴趣，本院推免细则列明，获奖后按条件认定，但你偏好单人，这场需要组队" ||
		*recognized.Fit != *team.Fit {
		t.Fatalf("recognized contest did not carry conditional award wording: %+v", recognized)
	}
	order := cards()
	for i := 1; i < len(order); i++ {
		if *order[i-1].Fit < *order[i].Fit {
			t.Fatalf("cards not ordered by fit: %+v", order)
		}
	}

	// The recommendation intent reweights recognition: it matters less once the student opts out.
	call(t, handler, "PUT", "/api/v1/profile", profile("false"), token, 200)
	off := byID()
	if offRecognized := off["competition:recognized-contest-2026"]; offRecognized.Fit == nil || *offRecognized.Fit >= *recognized.Fit {
		t.Fatalf("recommendation intent did not reweight recognition: %+v vs %+v", offRecognized, recognized)
	}

	call(t, handler, "PUT", "/api/v1/profile/personalization", `{"enabled":false}`, token, 204)
	plain := cards()
	if len(plain) != 4 {
		t.Fatalf("personalization off returned unexpected cards: %+v", plain)
	}
	for _, card := range plain {
		if card.Fit != nil || card.Reason != "当前可报名" || card.Unknowns != nil {
			t.Fatalf("personalization off leaked fit: %+v", card)
		}
	}
}

func TestCompetitionListRanksWithSharedRules(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "list.db"))
	now := time.Now().In(beijing)
	all := []string{"大一", "大二", "大三", "大四"}
	editions := []competition.Edition{
		fitEdition(now, "solo-contest-2026", []string{"超算"}, "individual", all, true),
		fitEdition(now, "team-contest-2026", []string{"超算"}, "team", all, false),
		fitEdition(now, "unrelated-contest-2026", []string{"数学建模"}, "team", all, false),
		fitEdition(now, "unknown-contest-2026", nil, "unknown", nil, false),
		fitEdition(now, "senior-contest-2026", []string{"超算"}, "team", []string{"大三", "大四"}, false),
	}
	if _, err := db.ImportCompetitions(t.Context(), editions, ""); err != nil {
		t.Fatal(err)
	}
	token := plannerToken(t, handler, "列表学生")
	call(t, handler, "PUT", "/api/v1/profile",
		`{"college":"`+pilotCollege+`","major":"物理学","enrollmentYear":2026,"grade":"大一","targetCohort":2027,`+
			`"interests":["HPC"],"weeklyHours":8,"teamPreference":"单人参赛","recommendationIntent":true}`, token, 200)

	type listed struct {
		ID       string   `json:"id"`
		Eligible *bool    `json:"eligible"`
		Fit      *int     `json:"fit"`
		Reason   string   `json:"reason"`
		Unknowns []string `json:"unknowns"`
	}
	items := func(query string) []listed {
		t.Helper()
		response := bodyAs[struct{ Groups []struct{ Items []listed } }](t, call(t, handler, "GET", "/api/v1/competitions"+query, "", token, 200))
		flat := []listed{}
		for _, group := range response.Groups {
			flat = append(flat, group.Items...)
		}
		return flat
	}
	if got := items(""); len(got) != 1 || got[0].ID != "solo-contest-2026" {
		t.Fatalf("default list should contain the recognized contest only: %+v", got)
	}
	// The full catalog stays searchable, including flagged, ineligible entries.
	if got := items("?view=all"); len(got) != len(editions) {
		t.Fatalf("list dropped competitions: %+v", got)
	}
	byID := map[string]listed{}
	for _, item := range items("?view=all") {
		byID[item.ID] = item
	}
	if senior := byID["senior-contest-2026"]; senior.Eligible == nil || *senior.Eligible || senior.Fit == nil ||
		senior.Reason != "仅限大三、大四参加，你目前不符合条件" {
		t.Fatalf("ineligible competition was not flagged: %+v", senior)
	}
	if unknown := byID["unknown-contest-2026"]; unknown.Eligible == nil || !*unknown.Eligible || unknown.Fit == nil ||
		!contains(unknown.Unknowns, "组队方式待核实") || !contains(unknown.Unknowns, "比赛方向待核实") ||
		!contains(unknown.Unknowns, "年级资格待核实") {
		t.Fatalf("unverified catalog data was not reported as unknown: %+v", unknown)
	}
	if solo, team := byID["solo-contest-2026"], byID["team-contest-2026"]; solo.Fit == nil || team.Fit == nil ||
		*solo.Fit <= *team.Fit || solo.Reason != "匹配超算兴趣，本院推免细则列明，获奖后按条件认定，个人参赛，符合你的偏好" {
		t.Fatalf("team preference did not order the list: solo=%+v team=%+v", solo, team)
	}
	order := items("?view=all")
	if order[len(order)-1].ID != "senior-contest-2026" {
		t.Fatalf("ineligible competition must rank last: %+v", order)
	}
	for i := 1; i < len(order)-1; i++ {
		if *order[i-1].Fit < *order[i].Fit {
			t.Fatalf("list not ordered by fit: %+v", order)
		}
	}

	call(t, handler, "PUT", "/api/v1/profile/personalization", `{"enabled":false}`, token, 204)
	for _, item := range items("?view=all") {
		if item.Fit != nil || item.Eligible != nil || item.Reason != "" || item.Unknowns != nil {
			t.Fatalf("personalization off leaked ranking fields: %+v", item)
		}
	}
}

func TestSharedRankingRules(t *testing.T) {
	if recommend.TeamPreference("愿意组队") != "team" || recommend.TeamPreference("单人参赛") != "individual" ||
		recommend.TeamPreference("都可以") != "either" || recommend.TeamPreference("") != "" {
		t.Fatal("team preference was not folded onto the catalog vocabulary")
	}
	if recommend.Topic("HPC") != "超算" || recommend.Topic("高性能计算") != "超算" || recommend.Similarity("HPC", "超算") != 1 {
		t.Fatal("HPC aliases were not folded onto one label")
	}
	if recommend.Similarity("算法", "物理") != 0 || recommend.Similarity("算", "算法") != 0 ||
		recommend.Similarity("设计", "程序设计") != 0 || recommend.Similarity("建模", "数学建模") != 0 {
		t.Fatal("unrelated labels matched")
	}
	intent, hours, weeks, days := true, 8.0, 6, 60
	student := recommend.Student{Grade: "大二", Interests: []string{"超算"}, WeeklyHours: &hours,
		TeamPreference: "单人参赛", WantsRecommendation: &intent}
	blocked := recommend.Rank(student, recommend.Competition{Topics: []string{"超算"}, EligibleGrades: []string{"大三"}, TeamMode: "team"})
	if blocked.Eligible || blocked.Fit != 0 {
		t.Fatalf("official grade mismatch must be ineligible: %+v", blocked)
	}
	ranked := recommend.Rank(student, recommend.Competition{Topics: []string{"HPC"}, EligibleGrades: []string{"大一", "大二"},
		TeamMode: "team", PrepWeeks: &weeks, DaysToDeadline: &days})
	if ranked.Reason != "匹配超算兴趣，距报名截止还有 60 天，建议备赛 6 周，但你偏好单人，这场需要组队" {
		t.Fatalf("plain reason: %q", ranked.Reason)
	}
	unverified := recommend.Rank(recommend.Student{Grade: "大二"},
		recommend.Competition{Topics: []string{"超算"}, EligibleGrades: []string{"大一", "大二"}, TeamMode: "unknown"})
	if len(unverified.Unknowns) != 1 || unverified.Unknowns[0] != "组队方式待核实" {
		t.Fatalf("optional preferences should not appear as missing contest facts: %+v", unverified.Unknowns)
	}
	wrongInterest := recommend.Rank(recommend.Student{Interests: []string{"设计"}},
		recommend.Competition{Topics: []string{"程序设计"}})
	rightInterest := recommend.Rank(recommend.Student{Interests: []string{"程序设计"}},
		recommend.Competition{Topics: []string{"程序设计"}})
	if wrongInterest.Reason != "" || rightInterest.Reason != "匹配程序设计兴趣" || wrongInterest.Fit >= rightInterest.Fit {
		t.Fatalf("partial interest match influenced ranking: %+v vs %+v", wrongInterest, rightInterest)
	}
}
