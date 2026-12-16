package server

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

func gapEdition(now time.Time) competition.Edition {
	return competition.Edition{SchemaVersion: 1, ID: "gap-contest-2026", CompetitionID: "gap-contest", Name: "联调竞赛", Label: "2026 年",
		Level: "national", PublicationStatus: "published", TeamMode: "team", VerifiedOn: now.Format(time.DateOnly),
		Sources: []competition.Source{{ID: "official", Title: "官方公告", Publisher: "主办方", URL: "https://example.edu/gap"}},
		Windows: []competition.Window{{ID: "entry", Stage: "校内报名", Scope: "campus", Verification: "verified", Entry: true, SourceID: "official",
			OpensAt: now.AddDate(0, 0, -1).Format(time.DateOnly), ClosesAt: now.AddDate(0, 0, 4).Format(time.DateOnly)}},
		Recognitions: []competition.Recognition{{ID: "physics-rule", College: pilotCollege, Majors: []string{"物理学"}, Cohort: 2027,
			Status: "listed", PublishedYear: 2026, Clause: competition.RecognitionClause{SourceID: "official", Section: "第二条"}}},
	}
}

func TestWorkspaceGapsAcrossAccounts(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "workspace.db"))
	importTestAcademic(t, db)
	alice := plannerToken(t, handler, "工作区甲")
	bob := plannerToken(t, handler, "工作区乙")
	now := time.Now().In(beijing)
	edition := gapEdition(now)
	if _, err := db.ImportCompetitions(t.Context(), []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}
	const profile = `{"college":"物理学院","major":"物理学","enrollmentYear":2026,"grade":"大一","targetCohort":2027}`
	call(t, handler, "PUT", "/api/v1/profile", profile, alice, 200)
	call(t, handler, "POST", "/api/v1/favorites/competitions/"+edition.ID, "", alice, 204)
	call(t, handler, "POST", "/api/v1/curricula/select", `{"curriculumId":"`+pilotPlan+`"}`, alice, 204)
	event := bodyAs[store.ScheduleEvent](t, call(t, handler, "POST", "/api/v1/schedule/events", `{"name":"课程答疑","date":"2026-12-12","period":3}`, alice, 201))
	call(t, handler, "DELETE", "/api/v1/schedule/events/"+event.ID, "", bob, 404)
	manual := bodyAs[store.ManualCourse](t, call(t, handler, "POST", "/api/v1/courses/manual", `{"name":"力学","term":"20261","credits":4,"category":"必修"}`, alice, 200))
	call(t, handler, "PUT", "/api/v1/course-preferences/"+manual.ID, `{"difficulty":"吃力"}`, alice, 204)
	path := "/api/v1/curricula/" + pilotPlan + "/memberships"
	body := `{"courseId":"` + manual.ID + `","moduleId":"core"}`
	call(t, handler, "POST", path, body, bob, 404)
	call(t, handler, "POST", path, body, alice, 204)
	call(t, handler, "POST", "/api/v1/curricula/"+pilotPlan+"/extracurricular-credits", `{"name":"劳动实践","pool":"required","credits":2}`, alice, 201)
	call(t, handler, "POST", "/api/v1/grades", `{"name":"力学","term":"20261","courseId":"`+manual.ID+`","score":88,"credits":4,"category":"必修"}`, alice, 201)
	if res := call(t, handler, "GET", "/api/v1/courses/manual", "", alice, 200); res.Body.String() != `{"items":[]}` {
		t.Fatalf("draft was not converted: %s", res.Body)
	}
	membership := bodyAs[struct{ Items []store.CurriculumMembership }](t, call(t, handler, "GET", path, "", alice, 200)).Items
	if len(membership) != 1 || !strings.HasPrefix(membership[0].CourseID, "gr_") {
		t.Fatalf("lost module confirmation: %+v", membership)
	}
	call(t, handler, "PUT", "/api/v1/plans/"+edition.ID+"/tasks", fmt.Sprintf(`{"tasks":[{"id":"todo","title":"准备材料","dueDate":%q,"done":false}]}`, now.Format(time.DateOnly)), alice, 200)
	path = "/api/v1/home"
	first := call(t, handler, "GET", path, "", alice, 200)
	for _, want := range []string{"favorite_deadline_soon", "task_due", "本院推免细则列明", "earned"} {
		if !strings.Contains(first.Body.String(), want) {
			t.Fatalf("missing %s from home: %s", want, first.Body)
		}
	}
	call(t, handler, "POST", "/api/v1/recommendations/competition:"+edition.ID+"/hide", "", alice, 204)
	if res := call(t, handler, "GET", path, "", alice, 200); strings.Contains(res.Body.String(), "本院推免细则列明") {
		t.Fatalf("hidden card still shown")
	}
	query := url.Values{"college": {pilotCollege}, "major": {"应用物理学"}, "cohort": {"2027"}}
	if res := call(t, handler, "GET", "/api/v1/competitions/"+edition.ID+"/recognitions?"+query.Encode(), "", alice, 200); strings.Contains(res.Body.String(), "physics-rule") {
		t.Fatalf("major-specific rule leaked")
	}
	read := func(token string) []store.Notification {
		return bodyAs[struct{ Items []store.Notification }](t, call(t, handler, "GET", "/api/v1/notifications", "", token, 200)).Items
	}
	items := read(alice)
	if len(items) != 2 || len(read(alice)) != 2 || len(read(bob)) != 0 {
		t.Fatalf("notification refresh is not idempotent or isolated: %+v", items)
	}
	call(t, handler, "POST", "/api/v1/notifications/"+items[0].ID+"/read", "", bob, 404)
	call(t, handler, "POST", "/api/v1/notifications/read-all", "", alice, 204)
	for _, item := range read(alice) {
		if !item.Read {
			t.Fatalf("notification not marked as read: %+v", item)
		}
	}
	edition.Windows[0].ClosesAt = now.AddDate(0, 0, 5).Format(time.DateOnly)
	edition.Recognitions[0].Clause.Section = "修订第二条"
	if _, err := db.ImportCompetitions(t.Context(), []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}
	revised := map[string]int{}
	for _, item := range read(alice) {
		revised[item.EventType]++
	}
	if revised["deadline_changed"] != 1 || revised["recognition_changed"] != 1 || revised["favorite_deadline_soon"] != 2 {
		t.Fatalf("new official versions did not generate all expected notices: %v", revised)
	}
	call(t, handler, "PUT", "/api/v1/notification-preferences", `{"favorite_deadline_soon":false,"deadline_changed":false}`, alice, 200)
	edition.Windows[0].ClosesAt = now.AddDate(0, 0, 6).Format(time.DateOnly)
	if _, err := db.ImportCompetitions(t.Context(), []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}
	final := map[string]int{}
	for _, item := range read(alice) {
		final[item.EventType]++
	}
	if final["deadline_changed"] != revised["deadline_changed"] || final["favorite_deadline_soon"] != revised["favorite_deadline_soon"] {
		t.Fatalf("disabled notification types created new notices: %v", final)
	}

	export := call(t, handler, "GET", "/api/v1/me/data/export", "", alice, 200)
	if !strings.Contains(export.Body.String(), "课程答疑") || strings.Contains(export.Body.String(), "password_hash") {
		t.Fatalf("invalid data export")
	}
	call(t, handler, "DELETE", "/api/v1/me/data/grades", "", alice, 204)
	call(t, handler, "POST", "/api/v1/auth/logout", "", alice, 204)
	call(t, handler, "GET", "/api/v1/me", "", alice, 401)
	call(t, handler, "DELETE", "/api/v1/me", "", bob, 204)
	call(t, handler, "GET", "/api/v1/me", "", bob, 401)
}

func TestCatalogReviewAndTeamPermissions(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "operator.db"))
	plannerToken(t, handler, "运营管理员")
	alice := plannerToken(t, handler, "队长甲")
	bob := plannerToken(t, handler, "队员乙")
	outsider := plannerToken(t, handler, "围观丙")
	if err := db.SetRole(t.Context(), "运营管理员", "admin"); err != nil {
		t.Fatal(err)
	}
	admin := loginAdminFixture(t, handler, "运营管理员")
	edition := gapEdition(time.Now().In(beijing))
	raw, err := json.Marshal(edition)
	if err != nil {
		t.Fatal(err)
	}
	call(t, handler, "GET", "/api/v1/admin/competitions", "", alice, 403)
	res := bodyAs[store.CatalogReview](t, call(t, handler, "POST", "/api/v1/admin/competitions", `{"payload":`+string(raw)+`}`, admin, 200))
	base := "/api/v1/admin/competitions/" + res.ID
	call(t, handler, "GET", "/api/v1/content/competitions/"+res.ID, "", "", 404)
	call(t, handler, "POST", base+"/publish", `{"version":1}`, admin, 409)
	call(t, handler, "POST", base+"/submit", `{"version":1}`, admin, 204)
	call(t, handler, "POST", base+"/approve", `{"version":2}`, admin, 204)
	call(t, handler, "POST", base+"/publish", `{"version":3}`, admin, 204)
	call(t, handler, "GET", "/api/v1/content/competitions/"+res.ID, "", "", 200)
	call(t, handler, "GET", base, "", admin, 200)
	call(t, handler, "GET", "/api/v1/admin/audit", "", admin, 200)

	team := bodyAs[struct{ ID string }](t, call(t, handler, "POST", "/api/v1/teams", `{"name":"跨账号队伍","competitionId":"`+edition.ID+`","intro":"联调组队","maxSize":2}`, alice, 201))
	teamPath := "/api/v1/teams/" + team.ID
	call(t, handler, "POST", teamPath+"/applications", "", bob, 204)
	bobMe := bodyAs[struct{ Account accountResponse }](t, call(t, handler, "GET", "/api/v1/me", "", bob, 200))
	decision := teamPath + "/applications/" + bobMe.Account.ID
	call(t, handler, "PUT", decision, `{"accept":true}`, outsider, 404)
	call(t, handler, "PUT", decision, `{"accept":true}`, alice, 204)
	call(t, handler, "POST", teamPath+"/applications", "", outsider, 409)
	call(t, handler, "POST", teamPath+"/tasks", `{"title":"共同任务","assigneeId":null}`, bob, 204)
	call(t, handler, "POST", teamPath+"/tasks", `{"title":"陌生人任务","assigneeId":null}`, outsider, 404)
	call(t, handler, "PUT", teamPath+"/nodes/gap-contest-2026:team", `{"done":true}`, bob, 204)
	read := func(token string) store.Team {
		return bodyAs[struct{ Items []store.Team }](t, call(t, handler, "GET", "/api/v1/teams", "", token, 200)).Items[0]
	}
	if team := read(bob); len(team.Tasks) != 1 || !team.Checked[edition.ID+":team"] {
		t.Fatalf("shared work unavailable: %+v", team)
	}
	if team := read(outsider); len(team.Tasks) != 0 || len(team.Applications) != 0 || len(team.Members) != 0 {
		t.Fatalf("private team details exposed: %+v", team)
	}
	call(t, handler, "DELETE", "/api/v1/me", "", alice, 204)
	if team := read(bob); team.OwnerID != bobMe.Account.ID {
		t.Fatalf("team was not transferred: %+v", team)
	}

	call(t, handler, "POST", base+"/expire", `{}`, admin, 204)
	call(t, handler, "GET", "/api/v1/content/competitions/"+res.ID, "", "", 404)
	items := bodyAs[struct{ Items []store.CatalogAudit }](t, call(t, handler, "GET", "/api/v1/admin/audit", "", admin, 200)).Items
	call(t, handler, "POST", base+"/rollback", fmt.Sprintf(`{"auditId":%d}`, items[0].ID), admin, 204)
	call(t, handler, "GET", "/api/v1/content/competitions/"+res.ID, "", "", 200)
}

func TestGradeImportResolutionAndVerifiedScale(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "grade-resolution.db"))
	bundle := academic.Bundle{SchemaVersion: 1, Policies: []academic.Policy{{
		ID: "p-scale-test", College: "等级测试学院", Cohort: 2027, Status: "published", IncludedCategories: []string{"必修"},
		Precision: 3, GradeScaleValues: map[string]float64{"A": 91}, VerifiedAt: "2026-12-10",
		Clauses: []academic.Clause{{SourceID: "test", Section: "第一条", SourceURL: "https://example.edu/scale"}},
	}}}
	if err := db.ImportAcademic(t.Context(), bundle); err != nil {
		t.Fatal(err)
	}
	token := plannerToken(t, handler, "等级测试")
	call(t, handler, "PUT", "/api/v1/profile", `{"college":"等级测试学院","major":"测试专业","enrollmentYear":2026,"grade":"大一","targetCohort":2027}`, token, 200)
	call(t, handler, "POST", "/api/v1/grades", `{"name":"成绩测试","term":"20261","credits":4,"gradeLabel":"A","category":"必修"}`, token, 201)
	data := map[string]any{"csv": "name,term,score,credits\n成绩测试,20261,79,4\n,20261,81,2"}
	encode := func() string { b, _ := json.Marshal(data); return string(b) }
	preview := bodyAs[struct{ Rows []store.GradeImportRow }](t, call(t, handler, "POST", "/api/v1/grades/import/preview", encode(), token, 200)).Rows
	if preview[0].Status != "conflict" || preview[0].Existing.Score != 91 || preview[1].Status != "missing" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	data["edits"] = []map[string]any{{"row": 2, "replaceVersion": preview[0].ExistingVersion}, {"row": 3, "skip": true}}
	call(t, handler, "POST", "/api/v1/grades/import/commit", encode(), token, 200)
	grades := bodyAs[struct{ Items []academic.GradeRecord }](t, call(t, handler, "GET", "/api/v1/grades", "", token, 200)).Items
	if len(grades) != 1 || grades[0].Score != 79 || grades[0].ID != preview[0].Existing.ID {
		t.Fatalf("replacement was not applied: %+v", grades)
	}
}
