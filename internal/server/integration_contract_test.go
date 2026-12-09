package server

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

func TestPublicCatalogCachingAndRecognitionScope(t *testing.T) {
	db, handler := openContractServer(t, filepath.Join(t.TempDir(), "public.db"))
	importTestAcademic(t, db)
	edition := competition.Edition{
		ID: "recognition-2026", CompetitionID: "recognition", Name: "测试赛事", Label: "2026 年",
		Level: "national", PublicationStatus: "published", VerifiedOn: "2026-12-08",
		Sources: []competition.Source{{ID: "notice", Title: "官方细则", Publisher: "物理学院", URL: "https://example.edu/policy"}},
		Recognitions: []competition.Recognition{{
			ID: "rule-2027", College: pilotCollege, Cohort: 2027, Status: "listed", PublishedYear: 2026,
			Clause: competition.RecognitionClause{SourceID: "notice", Section: "第三条"},
		}},
	}
	if _, err := db.ImportCompetitions(t.Context(), []competition.Edition{edition}, ""); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/content/competitions", "/content/curricula/" + url.PathEscape(pilotCollege),
		"/content/policies/" + url.PathEscape(pilotCollege)} {
		response := call(t, handler, "GET", "/api/v1"+path, "", "", 200)
		tag := response.Header().Get("ETag")
		if len(tag) == 0 || response.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("cache headers missing for %s", path)
		}
		req := httptest.NewRequest("GET", "https://hustorbit.test/api/v1"+path, nil)
		req.Header.Set("If-None-Match", "W/"+tag)
		cached := httptest.NewRecorder()
		handler.ServeHTTP(cached, req)
		if cached.Code != 304 || cached.Body.Len() != 0 {
			t.Fatalf("conditional response to %s: %d %s", path, cached.Code, cached.Body)
		}
	}
	const path = "/api/v1/competitions/recognition-2026/recognitions"
	token := plannerToken(t, handler, "认定测试")
	read := func(major string, cohort string) []recognitionItem {
		t.Helper()
		params := url.Values{"college": {major}, "cohort": {cohort}}
		return bodyAs[struct{ Items []recognitionItem }](t, call(t, handler, "GET", path+"?"+params.Encode(), "", token, 200)).Items
	}
	if items := read(pilotCollege, "2028"); len(items) != 1 || !items[0].Historical || items[0].Clause.SourceURL == "" {
		t.Fatalf("historical recognition missing source: %+v", items)
	}
	if items := read("其他学院", "2028"); len(items) != 0 {
		t.Fatalf("recognition leaked across college scope: %+v", items)
	}
	if items := read(pilotCollege, "2026"); len(items) != 0 {
		t.Fatalf("later cohort offered as historical: %+v", items)
	}
}

func TestGradeCSVPreviewAndAtomicImport(t *testing.T) {
	_, handler := openContractServer(t, filepath.Join(t.TempDir(), "csv.db"))
	alice := plannerToken(t, handler, "成绩导入甲")
	bob := plannerToken(t, handler, "成绩导入乙")
	const base = "/api/v1/grades"
	const csvHeader = "name,term,score,credits,category\n"
	body := func(csv string) string {
		encoded, err := json.Marshal(map[string]string{"csv": csv})
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	const initial = csvHeader + "力学,20261,88,3,必修\n"
	read := func(token string) []academic.GradeRecord {
		t.Helper()
		return bodyAs[struct{ Items []academic.GradeRecord }](t, call(t, handler, "GET", base, "", token, 200)).Items
	}
	preview := bodyAs[struct{ Rows []store.GradeImportRow }](t, call(t, handler, "POST", base+"/import/preview", body(initial), alice, 200))
	if len(preview.Rows) != 1 || preview.Rows[0].Status != "new" || preview.Rows[0].Row != 2 || len(read(alice)) != 0 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	call(t, handler, "POST", base+"/import/commit", body(initial), alice, 200)
	call(t, handler, "POST", base+"/import/commit", body(initial), alice, 200)
	assertErrorCode(t, call(t, handler, "POST", base+"/import/commit",
		body(csvHeader+"电磁学,20261,90,4,必修\n力学,20261,91,3,必修\n"), alice, 422), "IMPORT_CONFLICT")
	items := read(alice)
	if len(items) != 1 || items[0].Score != 88 || items[0].Source != "import" || items[0].Category != "必修" || len(read(bob)) != 0 {
		t.Fatalf("import changed existing grades or leaked across accounts: %+v", items)
	}
}

func TestProfilePreferenceRevertPreservesOtherFields(t *testing.T) {
	_, handler := openContractServer(t, filepath.Join(t.TempDir(), "revert.db"))
	token := plannerToken(t, handler, "画像恢复")
	const input = `{"college":"物理学院","major":"物理学","enrollmentYear":2026,"grade":"大一","targetCohort":2030,"interests":["硬件"],"weeklyHours":5}`
	const path = "/api/v1/profile/fields/weeklyHours/revert"
	call(t, handler, "PUT", "/api/v1/profile", input, token, 200)
	assertErrorCode(t, call(t, handler, "POST", path, "", token, 409), "PROFILE_NO_REVISION")
	const changed = `{"college":"物理学院","major":"应用物理学","enrollmentYear":2026,"grade":"大一","targetCohort":2030,"interests":["硬件"],"weeklyHours":0}`
	call(t, handler, "PUT", "/api/v1/profile", changed, token, 200)
	result := bodyAs[struct {
		Profile       profileResponse
		Value         float64
		PreviousValue float64
	}](t, call(t, handler, "POST", path, "", token, 200))
	if result.Value != 5 || result.PreviousValue != 0 || result.Profile.Major != "应用物理学" ||
		result.Profile.WeeklyHours == nil || *result.Profile.WeeklyHours != 5 {
		t.Fatalf("unexpected revert: %+v", result)
	}
}
