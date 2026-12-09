package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/store"
)

const (
	pilotCollege = "物理学院"
	pilotPolicy  = "pol-test-physics-2027"
	pilotPlan    = "cur-test-physics-2026"
)

func importTestAcademic(t *testing.T, db *store.Store) {
	t.Helper()
	bundle := academic.Bundle{SchemaVersion: 1,
		Curricula: []academic.Curriculum{{
			CurriculumSummary: academic.CurriculumSummary{
				ID: pilotPlan, College: pilotCollege, Major: "物理学", Version: "2026 级", Status: "published",
				Coverage: "普通班", EffectiveFrom: 2026, Direction: "普通班", SourceURL: "https://example.edu/curriculum",
			},
			File: academic.SourceFile{Path: "physics.pdf", Pages: "1–2", SHA256: strings.Repeat("a", 64)},
			Modules: []academic.Module{{ID: "core", Name: "必修", RequiredCredits: 4,
				Courses: []academic.Course{{Code: "PHY0633", Name: "力学", Credits: 4, Semester: 1}}}},
			ElectiveGroups: []academic.ElectiveGroup{}, Practice: []academic.Practice{},
			Substitutions: []academic.Substitution{}, VerifiedAt: "2026-12-08",
		}},
		Policies: []academic.Policy{{
			ID: pilotPolicy, College: pilotCollege, Cohort: 2027, Status: "published",
			IncludedCategories: []string{"必修", "限选"}, Precision: 2, FirstAcademicYears: 3, VerifiedAt: "2026-12-08",
			Clauses: []academic.Clause{{SourceID: "notice", Section: "第三条", SourceURL: "https://example.edu/policy"}},
		}},
	}
	for range 2 {
		if err := db.ImportAcademic(t.Context(), bundle); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCurriculaAndAcademicPolicies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "academic.db")
	db, handler := openContractServer(t, path)
	importTestAcademic(t, db)
	alice := plannerToken(t, handler, "培养方案甲")
	bob := plannerToken(t, handler, "培养方案乙")
	pathFor := func(year string) string {
		params := url.Values{"college": {pilotCollege}, "major": {"物理学"}, "enrollmentYear": {year}, "direction": {"普通班"}}
		return "/api/v1/curricula?" + params.Encode()
	}
	items := func(year, token string) []store.CurriculumChoice {
		t.Helper()
		return bodyAs[struct{ Items []store.CurriculumChoice }](t, call(t, handler, "GET", pathFor(year), "", token, 200)).Items
	}
	assertErrorCode(t, call(t, handler, "GET", pathFor("2026"), "", "", 401), "AUTH_REQUIRED")
	if found := items("2026", alice); len(found) != 1 || found[0].ID != pilotPlan || found[0].Selected {
		t.Fatalf("unexpected candidates: %+v", found)
	}
	if found := items("2027", alice); found == nil || len(found) != 0 {
		t.Fatalf("curriculum leaked across enrollment years: %+v", found)
	}
	detail := bodyAs[academic.Curriculum](t, call(t, handler, "GET", "/api/v1/curricula/"+pilotPlan, "", alice, 200))
	if detail.File.Pages != "1–2" || len(detail.Modules) != 1 || detail.Modules[0].Courses[0].Code != "PHY0633" {
		t.Fatalf("curriculum detail lost source or course data: %+v", detail)
	}
	assertErrorCode(t, call(t, handler, "POST", "/api/v1/curricula/select", `{"curriculumId":"missing"}`, alice, 404), "NOT_FOUND")
	call(t, handler, "POST", "/api/v1/curricula/select", `{"curriculumId":"`+pilotPlan+`"}`, alice, 204)
	if !items("2026", alice)[0].Selected || items("2026", bob)[0].Selected {
		t.Fatal("curriculum selection was not scoped to the selected account")
	}

	getPolicies := func(cohort string) []academic.Policy {
		t.Helper()
		params := url.Values{"college": {pilotCollege}, "cohort": {cohort}}
		return bodyAs[struct{ Items []academic.Policy }](t,
			call(t, handler, "GET", "/api/v1/academic/policies?"+params.Encode(), "", alice, 200)).Items
	}
	if policies := getPolicies("2027"); len(policies) != 1 || policies[0].ID != pilotPolicy ||
		policies[0].Clauses[0].SourceURL == "" {
		t.Fatalf("missing published policy or evidence: %+v", policies)
	}
	if policies := getPolicies("2030"); len(policies) != 1 || policies[0].Status != "unverified" {
		t.Fatalf("published rule leaked to another cohort: %+v", policies)
	}
	general := bodyAs[academic.Policy](t, call(t, handler, "GET", "/api/v1/academic/policies/general", "", alice, 200))
	if general.ID != "general" || general.Status != "published" {
		t.Fatalf("unexpected general rule: %+v", general)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = openContractServer(t, path)
	if !items("2026", alice)[0].Selected {
		t.Fatal("selected curriculum was lost after restart")
	}
}

func TestCurriculumV2Detail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "academic-v2.db")
	db, handler := openContractServer(t, path)
	importTestAcademic(t, db)
	bundle, err := academic.ReadBundle(filepath.Join("..", "academic", "testdata", "five-year.json"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.ImportAcademic(t.Context(), bundle); err != nil {
			t.Fatal(err)
		}
	}
	token := plannerToken(t, handler, "五年制学生")
	queries := url.Values{"college": {"测试学院"}, "enrollmentYear": {"2026"}}
	list := bodyAs[struct{ Items []store.CurriculumChoice }](t,
		call(t, handler, "GET", "/api/v1/curricula?"+queries.Encode(), "", token, 200))
	if len(list.Items) != 1 || list.Items[0].DurationYears != 5 {
		t.Fatalf("unexpected curriculum list: %+v", list)
	}
	detail := bodyAs[academic.Curriculum](t,
		call(t, handler, "GET", "/api/v1/curricula/cur-test-five-year", "", token, 200))
	credits := detail.CreditRequirements
	if credits == nil || credits.ExtracurricularRequiredMinCredits == nil || *credits.ExtracurricularRequiredMinCredits != 10 ||
		credits.ExtracurricularElectiveMinCredits == nil || *credits.ExtracurricularElectiveMinCredits != 4 {
		t.Fatalf("lost extracurricular credit requirements: %+v", credits)
	}
	if len(detail.ElectiveGroups) != 1 || len(detail.ElectiveGroups[0].Conditions) != 1 {
		t.Fatalf("lost elective condition: %+v", detail.ElectiveGroups)
	}
	condition := detail.ElectiveGroups[0].Conditions[0]
	if condition.MinCredits != 2 || condition.MinCourses != 1 || len(condition.Options) != 1 || condition.Options[0] != "TEST001" {
		t.Fatalf("unexpected elective condition: %+v", condition)
	}
	course := detail.Modules[0].Courses[0]
	practice := detail.Practice[0]
	if course.Semester != 9 || course.SemesterEnd != 10 || practice.Semester != 9 || practice.SemesterEnd != 10 {
		t.Fatalf("lost fifth-year semester ranges: %+v, %+v", course, practice)
	}
	legacy := call(t, handler, "GET", "/api/v1/curricula/"+pilotPlan, "", token, 200)
	if strings.Contains(legacy.Body.String(), `"durationYears"`) || strings.Contains(legacy.Body.String(), `"creditRequirements"`) {
		t.Fatalf("legacy curriculum gained new fields: %s", legacy.Body)
	}
}

func TestGradeMutationsInvalidateAffectedScenarios(t *testing.T) {
	const grades = "/api/v1/grades"
	const scenarios = "/api/v1/scenarios"
	path := filepath.Join(t.TempDir(), "grades.db")
	db, handler := openContractServer(t, path)
	importTestAcademic(t, db)
	alice := plannerToken(t, handler, "学业学生甲")
	bob := plannerToken(t, handler, "学业学生乙")
	call(t, handler, "PUT", "/api/v1/profile",
		`{"college":"物理学院","major":"物理学","enrollmentYear":2023,"grade":"大四","targetCohort":2027}`, alice, 200)

	const generalInput = `{"name":"通用推演","courseIds":["physics-planned"],"expected":{"physics-planned":90}}`
	const scopedInput = `{"name":"学院口径","policyId":"` + pilotPolicy + `","courseIds":["physics-planned"],"expected":{"physics-planned":91}}`
	general := bodyAs[academic.Scenario](t, call(t, handler, "POST", scenarios, generalInput, alice, 201))
	scoped := bodyAs[academic.Scenario](t, call(t, handler, "POST", scenarios, scopedInput, alice, 201))
	bobScenario := bodyAs[academic.Scenario](t, call(t, handler, "POST", scenarios, generalInput, bob, 201))
	assertErrorCode(t, call(t, handler, "POST", scenarios, `{"name":"缺少预期成绩","courseIds":[]}`, alice, 400), "VALIDATION_FAILED")
	assertErrorCode(t, call(t, handler, "POST", scenarios, `{"name":"未知口径","policyId":"unverified","courseIds":[],"expected":{}}`, alice, 400), "VALIDATION_FAILED")

	checkStale := func(generalStale, scopedStale bool) {
		t.Helper()
		items := bodyAs[struct{ Items []academic.Scenario }](t, call(t, handler, "GET", scenarios, "", alice, 200)).Items
		if len(items) != 2 {
			t.Fatalf("expected two personal scenarios, got %+v", items)
		}
		for _, item := range items {
			switch item.ID {
			case general.ID:
				if item.Stale != generalStale {
					t.Fatalf("general stale = %v, want %v", item.Stale, generalStale)
				}
			case scoped.ID:
				if item.Stale != scopedStale || item.Expected["physics-planned"] != 91 {
					t.Fatalf("scoped scenario stale or predictions invalid: %+v", item)
				}
			default:
				t.Fatal("scenario list included another student's scenario")
			}
		}
		bobs := bodyAs[struct{ Items []academic.Scenario }](t, call(t, handler, "GET", scenarios, "", bob, 200)).Items
		if len(bobs) != 1 || bobs[0].ID != bobScenario.ID || bobs[0].Stale {
			t.Fatalf("grade change affected another student: %+v", bobs)
		}
	}

	assertErrorCode(t, call(t, handler, "POST", grades, `{"name":"力学","term":"20231","credits":4}`, alice, 400), "VALIDATION_FAILED")
	const outside = `{"courseId":"unrelated","name":"物理课","term":"20261","score":0,"credits":4}`
	saved := bodyAs[academic.GradeRecord](t, call(t, handler, "POST", grades, outside, alice, 201))
	if saved.Score != 0 || saved.Source != "manual" || !strings.HasSuffix(saved.ConfirmedAt.Format(time.RFC3339), "+08:00") {
		t.Fatalf("invalid grade response: %+v", saved)
	}
	gradePath := grades + "/" + saved.ID
	checkStale(true, false)
	call(t, handler, "PUT", scenarios+"/"+general.ID, generalInput, alice, 200)
	call(t, handler, "PUT", gradePath, outside, alice, 200)
	checkStale(false, false)

	const inside = `{"courseId":"unrelated","name":"物理课","term":"20232","score":87.5,"credits":4}`
	call(t, handler, "PUT", gradePath, inside, alice, 200)
	checkStale(true, true)
	assertErrorCode(t, call(t, handler, "PUT", gradePath, inside, bob, 404), "NOT_FOUND")
	assertErrorCode(t, call(t, handler, "DELETE", gradePath, "", bob, 404), "NOT_FOUND")
	assertErrorCode(t, call(t, handler, "PUT", scenarios+"/"+scoped.ID, scopedInput, bob, 404), "NOT_FOUND")
	bobGrades := bodyAs[struct{ Items []academic.GradeRecord }](t, call(t, handler, "GET", grades, "", bob, 200)).Items
	if bobGrades == nil || len(bobGrades) != 0 {
		t.Fatal("grade records exposed across accounts")
	}

	const retake = `{"courseId":"unrelated","name":"物理课","term":"20241","score":88,"credits":4,"retake":true}`
	retaken := bodyAs[academic.GradeRecord](t, call(t, handler, "POST", grades, retake, alice, 201))
	aliceGrades := bodyAs[struct{ Items []academic.GradeRecord }](t, call(t, handler, "GET", grades, "", alice, 200)).Items
	if len(aliceGrades) != 2 || retaken.ID == saved.ID || !retaken.Retake {
		t.Fatal("retake replaced an independent historical record")
	}

	call(t, handler, "PUT", scenarios+"/"+general.ID, generalInput, alice, 200)
	call(t, handler, "PUT", scenarios+"/"+scoped.ID, scopedInput, alice, 200)
	checkStale(false, false)
	call(t, handler, "DELETE", gradePath, "", alice, 204)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = openContractServer(t, path)
	checkStale(true, true)
	call(t, handler, "DELETE", scenarios+"/"+scoped.ID, "", alice, http.StatusNoContent)
	assertErrorCode(t, call(t, handler, "DELETE", scenarios+"/"+scoped.ID, "", alice, 404), "NOT_FOUND")
}

func TestScenarioBoundaryVocabulary(t *testing.T) {
	body, err := json.Marshal(academic.ScenarioInput{Name: "空场景", CourseIDs: []string{}, Expected: map[string]float64{}})
	if err != nil {
		t.Fatal(err)
	}
	_, handler := openContractServer(t, filepath.Join(t.TempDir(), "scenario.db"))
	token := plannerToken(t, handler, "场景学生")
	call(t, handler, "POST", "/api/v1/scenarios", string(body), token, 201)
}
