package server

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"hustorbit-backend/internal/competition"
)

func TestCompetitionListAndDetailContract(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "catalog.db"))
	account := bodyAs[testAuthResult](t, call(t, handler, "POST", "/api/v1/auth/register", `{"nickname":"demo","password":"password"}`, "", 201))
	token := account.Token
	const path = "/api/v1/competitions"
	now := time.Now().In(beijing)
	previousDay := now.AddDate(0, 0, -2).Format(time.DateOnly)
	nextDay := now.AddDate(0, 0, 2).Format(time.DateOnly)

	edition := competition.Edition{
		ID: "contest-2026", CompetitionID: "contest", Name: "算法大赛", Label: "第十二届（2026 年）",
		Level: "national", Category: "学科竞赛", PublicationStatus: "published", VerifiedOn: previousDay,
		Aliases: []string{"contest"}, Organizers: []string{"组委会"}, Topics: []string{"算法"},
		TeamMode: "team", EligibleGrades: []string{"大二"},
		Sources: []competition.Source{{ID: "notice", Title: "官方通知", Publisher: "组委会", URL: "https://example.edu/notice"}},
		Windows: []competition.Window{
			{ID: "campus", Scope: "campus", Stage: "校内报名", Entry: true, Verification: "verified",
				OpensAt: now.AddDate(0, 0, -4).Format(time.DateOnly), ClosesAt: previousDay + "T00:00:00+08:00", SourceID: "notice"},
			{ID: "advance", Scope: "national", Stage: "已晋级队伍登记", Verification: "verified",
				OpensAt: previousDay, ClosesAt: nextDay, SourceID: "notice"},
		},
	}
	history := edition
	history.ID, history.Label = "contest-2025", "2025 年"
	history.Awards = []competition.Award{{Name: "一等奖", SourceID: "notice"}}
	open := edition
	open.ID, open.Name, open.CompetitionID, open.TeamMode = "other-2026", "创作大赛", "other", "individual"
	open.Windows = []competition.Window{{ID: "apply", Scope: "national", Stage: "报名", Entry: true, Verification: "verified",
		OpensAt: previousDay, ClosesAt: nextDay, SourceID: "notice"}}
	catalog := edition
	catalog.ID, catalog.CompetitionID, catalog.Label = "recognized-catalog", "recognized", "届次待核实"
	catalog.Name, catalog.Windows = "认定名录赛事", nil
	catalog.Recognitions = []competition.Recognition{{
		ID: "rule", College: "计算机科学与技术学院", Cohort: 2027, Status: "listed",
		Clause: competition.RecognitionClause{SourceID: "notice", Section: "赛事名录"},
	}}
	untitled := catalog
	untitled.ID, untitled.CompetitionID, untitled.Recognitions = "uncited-catalog", "uncited", nil
	editions := []competition.Edition{edition, history, open, catalog}
	for i := range competitionPageSize {
		row := open
		row.ID = fmt.Sprintf("filler-%02d-2026", i)
		editions = append(editions, row)
	}
	if _, err := db.ImportCompetitions(t.Context(), append(editions, untitled), ""); err != nil {
		t.Fatal(err)
	}
	type listResponse struct {
		AsOf       string
		Groups     []competitionGroup
		NextCursor *string
	}
	assertErrorCode(t, call(t, handler, "GET", path, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "GET", path+"?cursor=@", "", token, 400), "VALIDATION_FAILED")
	assertErrorCode(t, call(t, handler, "GET", path+"?view=unknown", "", token, 400), "VALIDATION_FAILED")
	list := bodyAs[listResponse](t, call(t, handler, "GET",
		path+"?status=closed&teamMode=team&q=contest&grade=%E5%A4%A7%E4%BA%8C", "", token, 200))
	if len(list.Groups) != 4 || list.Groups[3].Status != "closed" || len(list.Groups[3].Items) != 2 ||
		list.Groups[0].Items == nil || len(list.Groups[0].Items) != 0 || list.AsOf != now.Format(time.DateOnly) || list.NextCursor != nil {
		t.Fatalf("unexpected grouped response: %+v", list)
	}

	detail := bodyAs[struct {
		competitionItem
		Nodes   []competitionNode
		Sources []competitionSource
		Results []competitionResult
	}](t, call(t, handler, "GET", path+"/contest-2026", "", token, 200))
	wantDay := now.AddDate(0, 0, -3).Format(time.DateOnly)
	if detail.ID != edition.ID || detail.Edition != 2026 || detail.Level != "国家级" || !detail.HasInternalSelection ||
		detail.InternalDeadline == nil || *detail.InternalDeadline != wantDay ||
		detail.DeadlineTime == nil || *detail.DeadlineTime != previousDay+"T00:00:00+08:00" ||
		len(detail.Nodes) != 1 || detail.Nodes[0].Kind != "internal_registration" ||
		len(detail.Sources) != 1 || len(detail.Results) != 1 || detail.Results[0].Edition != 2025 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	dateOnly := bodyAs[competitionItem](t, call(t, handler, "GET", path+"/other-2026", "", token, 200))
	if dateOnly.DeadlineTime != nil || dateOnly.RegistrationEnd == nil || *dateOnly.RegistrationEnd != nextDay {
		t.Fatalf("unexpected date-only deadline: %+v", dateOnly)
	}
	catalogDetail := bodyAs[competitionItem](t, call(t, handler, "GET", "/api/v1/content/competitions/recognized-catalog", "", "", 200))
	if catalogDetail.Edition != 0 || catalogDetail.Status != "unannounced" || catalogDetail.RegistrationEnd != nil {
		t.Fatalf("unexpected recognition catalog detail: %+v", catalogDetail)
	}
	assertErrorCode(t, call(t, handler, "GET", path+"/uncited-catalog", "", token, 404), "NOT_FOUND")
	assertErrorCode(t, call(t, handler, "GET", path+"/absent", "", token, 404), "NOT_FOUND")

	first := bodyAs[listResponse](t, call(t, handler, "GET", path, "", token, 200))
	if first.NextCursor == nil {
		t.Fatal("first page is missing its cursor")
	}
	second := bodyAs[listResponse](t, call(t, handler, "GET", path+"?cursor="+*first.NextCursor, "", token, 200))
	ids := make(map[string]bool)
	for _, page := range []listResponse{first, second} {
		for _, group := range page.Groups {
			for _, item := range group.Items {
				if ids[item.ID] {
					t.Fatalf("duplicate edition across pages: %s", item.ID)
				}
				ids[item.ID] = true
			}
		}
	}
	if len(ids) != len(editions) || second.NextCursor != nil {
		t.Fatal("pagination did not return the complete catalog")
	}
}
