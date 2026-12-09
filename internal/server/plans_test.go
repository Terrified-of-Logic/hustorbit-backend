package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

const (
	favoritesPath = "/api/v1/favorites"
	favoritePath  = favoritesPath + "/competitions/planning-2026"
	planPath      = "/api/v1/plans/planning-2026"
	tasksPath     = planPath + "/tasks"
	ackPath       = planPath + "/acknowledge"
)

func planningEdition() competition.Edition {
	return competition.Edition{
		ID: "planning-2026", CompetitionID: "planning", Name: "校内选拔赛事", Label: "2026 年", Level: "national",
		PublicationStatus: "published", VerifiedOn: "2026-12-08", TeamMode: "team",
		Sources: []competition.Source{{ID: "notice", Title: "竞赛公告", Publisher: "组委会", URL: "https://example.edu/notice"}},
		Windows: []competition.Window{
			{ID: "campus-registration", Stage: "校内报名", Scope: "campus", Entry: true,
				ClosesAt: "2026-12-20T12:00:00+08:00", Verification: "verified", SourceID: "notice"},
			{ID: "team-deadline", Kind: "team_deadline", Stage: "组队截止", Scope: "campus",
				ClosesAt: "2026-12-18", Verification: "verified", SourceID: "notice"},
		},
	}
}

func publishPlanEdition(t *testing.T, db *store.Store, edition competition.Edition) {
	t.Helper()
	if _, err := db.ImportCompetitions(t.Context(), []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}
}

func plannerToken(t *testing.T, handler http.Handler, nickname string) string {
	t.Helper()
	payload, err := json.Marshal(credentials{Nickname: nickname, Password: "plan password"})
	if err != nil {
		t.Fatal(err)
	}
	return bodyAs[testAuthResult](t, call(t, handler, "POST", "/api/v1/auth/register", string(payload), "", 201)).Token
}

func TestFavoritesContract(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "favorites.sqlite"))
	edition := planningEdition()
	publishPlanEdition(t, db, edition)
	alice := plannerToken(t, handler, "收藏学生甲")
	bob := plannerToken(t, handler, "收藏学生乙")

	items := func(token string) []competitionItem {
		t.Helper()
		return bodyAs[struct{ Items []competitionItem }](t, call(t, handler, "GET", favoritesPath, "", token, 200)).Items
	}
	assertErrorCode(t, call(t, handler, "GET", favoritesPath, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "POST", favoritePath, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "DELETE", favoritePath, "", "", 401), "AUTH_REQUIRED")
	for _, method := range []string{"POST", "DELETE"} {
		assertErrorCode(t, call(t, handler, method, favoritesPath+"/competitions/missing", "", alice, 404), "NOT_FOUND")
	}
	for range 2 {
		res := call(t, handler, "POST", favoritePath, "", alice, 204)
		if res.Body.Len() != 0 {
			t.Fatal("favorite 204 response has a body")
		}
	}
	if got := items(alice); len(got) != 1 || got[0].ID != edition.ID || got[0].Name != edition.Name {
		t.Fatalf("favorite must use CompetitionItem and deduplicate: %+v", got)
	}
	if got := items(bob); got == nil || len(got) != 0 {
		t.Fatalf("favorites leaked between accounts: %+v", got)
	}
	call(t, handler, "POST", favoritePath, "", bob, 204)
	for range 2 {
		call(t, handler, "DELETE", favoritePath, "", alice, 204)
	}
	if len(items(alice)) != 0 || len(items(bob)) != 1 {
		t.Fatal("canceling one user's favorite affected another user")
	}
	edition.PublicationStatus = "withdrawn"
	publishPlanEdition(t, db, edition)
	if len(items(bob)) != 0 {
		t.Fatal("withdrawn edition appeared in favorites")
	}
	assertErrorCode(t, call(t, handler, "POST", favoritePath, "", bob, 404), "NOT_FOUND")
	call(t, handler, "DELETE", favoritePath, "", bob, 204)
}

func TestPlanTasksAndOfficialAcknowledgement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plans.sqlite")
	db, handler := openContractServer(t, path)
	alice := plannerToken(t, handler, "备赛学生甲")
	bob := plannerToken(t, handler, "备赛学生乙")
	edition := planningEdition()
	publishPlanEdition(t, db, edition)
	call(t, handler, "PUT", "/api/v1/profile",
		`{"college":"计算机学院","major":"软件工程","enrollmentYear":2025,"grade":"大二","targetCohort":2029,"weeklyHours":5}`, alice, 200)

	get := func(token string) planResponse {
		t.Helper()
		return bodyAs[planResponse](t, call(t, handler, "GET", planPath, "", token, 200))
	}
	save := func(body, token string) planResponse {
		t.Helper()
		return bodyAs[planResponse](t, call(t, handler, "PUT", tasksPath, body, token, 200))
	}
	for _, endpoint := range []struct{ method, path string }{
		{"GET", planPath}, {"PUT", tasksPath}, {"POST", ackPath},
	} {
		assertErrorCode(t, call(t, handler, endpoint.method, endpoint.path, "", "", 401), "AUTH_REQUIRED")
	}
	assertErrorCode(t, call(t, handler, "GET", "/api/v1/plans/missing", "", alice, 404), "NOT_FOUND")
	assertErrorCode(t, call(t, handler, "PUT", "/api/v1/plans/missing/tasks", `{"tasks":[]}`, alice, 400), "VALIDATION_FAILED")
	initial := get(alice)
	if initial.CompetitionID != edition.ID || initial.Tasks == nil || len(initial.Tasks) != 0 ||
		len(initial.OfficialNodes) != 2 || initial.OfficialNodes[0].Changed ||
		initial.Assumptions.WeeklyHours == nil || *initial.Assumptions.WeeklyHours != 5 ||
		!strings.HasSuffix(initial.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"), "+08:00") {
		t.Fatalf("invalid initial plan: %+v", initial)
	}
	for _, bad := range []string{
		`{"tasks":null}`,
		`{"tasks":[{"id":"t","title":"任务"}]}`,
		`{"tasks":[{"id":"t","title":"任务","done":false,"dueDate":"2026-02-31"}]}`,
		`{"tasks":[{"id":"t","title":"任务","done":false,"affectedBy":"from-another-edition"}]}`,
		`{"tasks":[{"id":"t","title":"任务","done":false},{"id":"t","title":"重复","done":true}]}`,
	} {
		assertErrorCode(t, call(t, handler, "PUT", tasksPath, bad, alice, 400), "VALIDATION_FAILED")
	}
	const original = `{"tasks":[{"id":"t-1","title":"校内报名材料","done":false,"dueDate":"2026-12-17","affectedBy":"campus-registration"}]}`
	save(original, alice)
	if len(get(bob).Tasks) != 0 {
		t.Fatal("personal tasks leaked between users")
	}
	save(original, bob)

	edition.Description = "仅更新赛事简介"
	publishPlanEdition(t, db, edition)
	if got := get(alice); got.OfficialNodes[0].Changed || got.Tasks[0].NodeID != nil {
		t.Fatalf("unrelated release marked an official node changed: %+v", got)
	}
	edition.Windows[0].ClosesAt = "2026-12-20T13:00:00+08:00"
	edition.Windows[1] = competition.Window{ID: "submission", Kind: "submission", Stage: "作品提交", Scope: "national",
		Verification: "unconfirmed", SourceID: "notice"}
	publishPlanEdition(t, db, edition)
	pending := get(alice)
	if len(pending.OfficialNodes) != 3 || !pending.OfficialNodes[0].Changed || !pending.OfficialNodes[1].Changed ||
		!pending.OfficialNodes[2].Changed || pending.OfficialNodes[2].ID != "team-deadline" ||
		pending.OfficialNodes[2].Date != nil || len(pending.Assumptions.UnannouncedNodes) != 1 ||
		pending.Tasks[0].NodeID == nil || *pending.Tasks[0].NodeID != "campus-registration" ||
		pending.Tasks[0].DueDate == nil || *pending.Tasks[0].DueDate != "2026-12-17" {
		t.Fatalf("expected changed, added and removed nodes without altering personal tasks: %+v", pending)
	}

	const adjusted = `{"tasks":[{"id":"t-1","title":"材料已准备","done":true,"dueDate":"2026-12-18","affectedBy":null}]}`
	saved := save(adjusted, alice)
	if !saved.OfficialNodes[0].Changed || !saved.Tasks[0].Done {
		t.Fatal("saving a task must keep pending official changes visible")
	}
	for range 2 {
		call(t, handler, "POST", ackPath, "", alice, 204)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, handler = openContractServer(t, path)
	confirmed := get(alice)
	if len(confirmed.OfficialNodes) != 2 || confirmed.OfficialNodes[0].Changed || confirmed.OfficialNodes[1].Changed ||
		len(confirmed.Tasks) != 1 || !confirmed.Tasks[0].Done || confirmed.Tasks[0].NodeID != nil ||
		confirmed.Tasks[0].DueDate == nil || *confirmed.Tasks[0].DueDate != "2026-12-18" || !get(bob).OfficialNodes[0].Changed {
		t.Fatalf("acknowledgement did not persist per account: %+v", confirmed)
	}
	call(t, handler, "POST", favoritePath, "", alice, 204)
	call(t, handler, "DELETE", favoritePath, "", alice, 204)
	if len(get(alice).Tasks) != 1 {
		t.Fatal("cancelling a favorite deleted the user's plan")
	}

	edition.Windows[0].ClosesAt = "2026-12-21T13:00:00+08:00"
	publishPlanEdition(t, db, edition)
	if got := get(alice); !got.OfficialNodes[0].Changed || got.Tasks[0].NodeID == nil {
		t.Fatal("acknowledging one version discarded the task's official anchor")
	}
	if got := save(`{"tasks":[]}`, alice); got.Tasks == nil || len(got.Tasks) != 0 || !got.OfficialNodes[0].Changed {
		t.Fatalf("empty replacement did not clear the task list: %+v", got)
	}
}
