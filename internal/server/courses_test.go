package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/store"
)

func TestCreditResolutionAcrossApplicablePlans(t *testing.T) {
	plan := func(code string, credit float64) academic.Curriculum {
		return academic.Curriculum{Modules: []academic.Module{{Courses: []academic.Course{{
			Code: code, Name: "大学体育（三）", Credits: credit,
		}}}}}
	}
	ref := []store.CourseRef{{ID: "test-course", Name: "大学体育（三）"}}
	for _, test := range []struct {
		name, status string
		plans        []academic.Curriculum
	}{
		{"same course and credits", "confirmed", []academic.Curriculum{plan("PHE0023", 0.4), plan("PHE0023", 0.4)}},
		{"different course codes", "candidate", []academic.Curriculum{plan("PHE0023", 0.4), plan("PHE0043", 0.4)}},
		{"different credits", "candidate", []academic.Curriculum{plan("PHE0023", 0.4), plan("PHE0023", 1.2)}},
		{"one plan does not list the course", "candidate", []academic.Curriculum{plan("PHE0023", 0.4), {}}},
		{"no sources", "missing", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := creditContext{curricula: test.plans}
			result := data.resolve(ref, nil)
			if result.info.Status != test.status || result.candidates == nil {
				t.Fatalf("expected %s and a candidate list, got %+v", test.status, result)
			}
			if test.status == "confirmed" && (result.info.Value == nil || *result.info.Value != 0.4) {
				t.Fatalf("expected 0.4 credits, got %+v", result.info)
			}
		})
	}
}

func TestTrainingCourseEvaluationUsesCatalogNames(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/me":
			mockJSON(w, 200, `{"nickname":"课程源"}`)
		case "/v1/schedule/terms":
			mockJSON(w, 200, `{"terms":[{"id":"20261","name":"秋季","start_date":"2026-09-01","end_date":"2027-01-18","weeks":18,"current":true}]}`)
		case "/v1/schedule/terms/20261":
			mockJSON(w, 200, `{"id":"20261","name":"秋季","start_date":"2026-09-01","end_date":"2027-01-18","weeks":18,"current":true,
				"courses":[{"name":"[工训]\n电子工艺基础","custom":false,"lessons":[{"weekday":1,"weeks":[1],"start_period":1,"end_period":2,"teacher":"高老师；陈老师"}]},
				{"name":"未录评价课程","custom":false,"lessons":[]}],"events":[]}`)
		case "/v1/me/courses/completed":
			mockJSON(w, 200, `{"items":[]}`)
		case "/v1/courses/search":
			if r.URL.Query().Get("keyword") == "电子工艺基础" {
				mockJSON(w, 200, `{"items":[{"name":"电子工艺基础","teacher":"陈老师"},{"name":"电子工艺基础实践","teacher":"高老师"}],"has_more":false}`)
			} else {
				mockJSON(w, 200, `{"items":[],"has_more":false}`)
			}
		case "/v1/courses/detail":
			values := r.URL.Query()
			if values.Get("name") == "电子工艺基础" && values.Get("teacher") == "陈老师" {
				mockJSON(w, 200, `{"name":"电子工艺基础","teacher":"陈老师","reviews":[{"id":"r1","rating":"很赞","content":"课程评价","time":"2026-12-10T00:00:00Z"}]}`)
			} else if values.Get("name") == "电子工艺基础" {
				mockJSON(w, 400, `{"error":{"code":"validation_error"}}`)
			} else {
				mockJSON(w, 404, `{"error":{"code":"not_found"}}`)
			}
		default:
			t.Errorf("unexpected upstream call: %s", r.URL.Path)
			mockJSON(w, 500, `{}`)
		}
	}))
	t.Cleanup(upstream.Close)
	db, handler := openBingyanServer(t, filepath.Join(t.TempDir(), "training-course.db"), upstream.URL)
	importTestAcademic(t, db)
	user := registerBingyanUser(t, handler, "工训评价测试")
	call(t, handler, "POST", "/api/v1/bingyan/connect", `{"apiKey":"`+aliceKey+`"}`, user.Token, 200)
	feed := bodyAs[coursesResponse](t, call(t, handler, "GET", "/api/v1/courses", "", user.Token, 200))
	for _, tc := range []struct {
		index   int
		reviews int
	}{{0, 1}, {1, 0}} {
		data := bodyAs[struct{ Reviews []evaluationReview }](t,
			call(t, handler, "GET", "/api/v1/courses/"+feed.Schedule[tc.index].ID+"/evaluation", "", user.Token, 200))
		if data.Reviews == nil || len(data.Reviews) != tc.reviews {
			t.Fatalf("course %s: %+v", feed.Schedule[tc.index].Name, data)
		}
	}
	grade := bodyAs[struct{ Credits float64 }](t, call(t, handler, "POST", "/api/v1/grades",
		`{"name":"体育","term":"20261","score":90,"credits":0.4}`, user.Token, 201))
	if grade.Credits != 0.4 {
		t.Fatalf("fractional plan credits were lost: %+v", grade)
	}
	call(t, handler, "POST", "/api/v1/courses/manual",
		`{"id":"manual-large","name":"临床研究","term":"20261","credits":44,"category":"实践"}`, user.Token, 200)

}

func TestCoursesResourcesAndCreditConfirmation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/me":
			mockJSON(w, 200, `{"nickname":"课程源"}`)
		case "/v1/schedule/terms":
			mockJSON(w, 200, `{"terms":[{"id":"20261","name":"秋季","start_date":"2026-09-01","end_date":"2027-01-18","weeks":18,"current":true}]}`)
		case "/v1/schedule/terms/20261":
			mockJSON(w, 200, `{"id":"20261","name":"秋季","start_date":"2026-09-01","end_date":"2027-01-18","weeks":18,"current":true,
				"courses":[
					{"name":"力学","custom":false,"lessons":[{"weekday":1,"weeks":[1,2],"start_period":1,"end_period":2,"teacher":"张老师","location":"东九"}]},
					{"name":"数据库系统","custom":false,"lessons":[{"weekday":2,"weeks":[2],"start_period":3,"end_period":4,"teacher":"白杨"}]},
					{"name":"同名自定义事项","custom":true,"lessons":[]}],
				"events":[{"name":"答疑","date":"2026-12-11","period":5}]}`)
		case "/v1/me/courses/completed":
			mockJSON(w, 200, `{"items":[{"name":"微积分","teacher":"李四","term":"20251","type":"me","matched":false}],"total":1}`)
		case "/v1/wiki/search":
			if r.URL.Query().Get("q") != "数据库系统" || r.URL.Query().Get("page") != "2" || r.URL.Query().Get("page_size") != "5" {
				t.Error("course Wiki query did not use course name and frontend pagination")
			}
			mockJSON(w, 200, `{"items":[
				{"id":"wiki-2","title":"复习指导","url":"https://wiki.hust.example/pages/two","tags":[],"download_count":0,"updated_at":"2026-11-20T02:00:00Z"},
				{"id":"wiki-1","title":"数据库系统试卷","url":"https://wiki.hust.example/pages/one","tags":["数据库系统"],"download_count":13,"updated_at":"2026-11-20T02:00:00Z","category":{"name":"数据库系统"}}
			],"page":2,"page_size":5,"has_more":true}`)
		case "/v1/courses/detail":
			if r.URL.Query().Get("name") != "数据库系统" || r.URL.Query().Get("teacher") != "白杨" {
				mockJSON(w, 404, `{"error":{"code":"not_found","message":"not found"}}`)
				return
			}
			reviews := make([]json.RawMessage, 0, 22)
			for i := range 22 {
				reviews = append(reviews, json.RawMessage(fmt.Sprintf(`{"id":"r%d","rating":"很赞","content":"课程评价",
					"author":"匿名同学","anonymous":true,"final_exam_intel":false,"likes":2,"reply_count":1,"time":"2026-11-01T00:00:00Z"}`, i)))
			}
			if err := json.NewEncoder(w).Encode(map[string]any{
				"name": "数据库系统", "teacher": "白杨", "credit": 3, "quality": 1.5, "review_count": 22,
				"completion_count": 15, "ratings": map[string]int{"很赞": 22}, "reviews": reviews,
			}); err != nil {
				t.Error(err)
			}
		default:
			mockJSON(w, 404, `{"error":{"code":"not_found","message":"not found"}}`)
		}
	}))
	t.Cleanup(upstream.Close)
	filename := filepath.Join(t.TempDir(), "courses.db")
	db, handler := openBingyanServer(t, filename, upstream.URL)
	importTestAcademic(t, db)
	alice := registerBingyanUser(t, handler, "课程学生甲")
	bob := registerBingyanUser(t, handler, "课程学生乙")
	physicsID := makeCourseRef("力学", "张老师", "").ID
	catalogID := makeCourseRef("数据库系统", "白杨", "").ID
	calculusID := makeCourseRef("微积分", "李四", "").ID
	const connect = "/api/v1/bingyan/connect"
	const courses = "/api/v1/courses"
	coursePath := courses + "/" + catalogID

	getCourses := func(token string) coursesResponse {
		t.Helper()
		return bodyAs[coursesResponse](t, call(t, handler, "GET", courses, "", token, 200))
	}
	disconnected := getCourses(alice.Token)
	if disconnected.Binding.Status != "disconnected" || disconnected.Term != nil || disconnected.Schedule == nil || disconnected.Completed == nil {
		t.Fatalf("unexpected disconnected course response: %+v", disconnected)
	}
	assertErrorCode(t, call(t, handler, "GET", courses, "", "", 401), "AUTH_REQUIRED")
	call(t, handler, "POST", connect, `{"apiKey":"`+aliceKey+`"}`, alice.Token, 200)
	call(t, handler, "POST", connect, `{"apiKey":"`+bobKey+`"}`, bob.Token, 200)
	call(t, handler, "POST", "/api/v1/curricula/select", `{"curriculumId":"`+pilotPlan+`"}`, alice.Token, 204)
	call(t, handler, "POST", "/api/v1/grades",
		`{"courseId":"`+calculusID+`","name":"微积分","term":"20251","score":88,"credits":5}`, alice.Token, 201)
	data := getCourses(alice.Token)
	if data.Term == nil || data.Term.ID != "20261" || !data.Term.Current || len(data.Schedule) != 3 ||
		len(data.Completed) != 1 || len(data.Events) != 1 {
		t.Fatalf("course aggregation lost schedule or completion records: %+v", data)
	}
	physics := data.Schedule[0]
	if physics.ID != physicsID || physics.Lessons[0].StartPeriod != 1 ||
		physics.Credits.Value == nil || *physics.Credits.Value != 4 || physics.Credits.Source != "curriculum" ||
		physics.Credits.Status != "confirmed" {
		t.Fatalf("curriculum credit or schedule mapping is incorrect: %+v", physics)
	}
	if data.Completed[0].Matched == nil || *data.Completed[0].Matched || data.Completed[0].Credits.Value == nil ||
		*data.Completed[0].Credits.Value != 5 || data.Completed[0].Credits.Source != "transcript" ||
		data.Schedule[2].Credits.Status != "missing" {
		t.Fatal("transcript priority or custom course isolation is incorrect")
	}
	assertErrorCode(t, call(t, handler, "GET", coursePath+"/credits", "", bob.Token, 404), "NOT_FOUND")

	materials := bodyAs[struct {
		Items    []materialItem
		Page     int
		PageSize int
		HasMore  bool
	}](t, call(t, handler, "GET", coursePath+"/materials?page=2", "", alice.Token, 200))
	if len(materials.Items) != 2 || materials.Items[0].URL != "https://wiki.hust.example/pages/one" ||
		materials.Items[0].DownloadCount != 13 || materials.Page != 2 || materials.PageSize != 5 || !materials.HasMore {
		t.Fatalf("Wiki detail URLs, ordering or pagination changed: %+v", materials)
	}
	evaluation := bodyAs[struct {
		ReviewCount int
		Ratings     map[string]int
		Reviews     []evaluationReview
	}](t, call(t, handler, "GET", coursePath+"/evaluation", "", alice.Token, 200))
	if evaluation.ReviewCount != 22 || len(evaluation.Reviews) != 20 || len(evaluation.Ratings) != 4 ||
		!evaluation.Reviews[0].Anonymous || evaluation.Reviews[0].Author != "匿名同学" {
		t.Fatalf("review conversion did not preserve anonymity or enforce the cap: %+v", evaluation)
	}
	options := bodyAs[struct{ Candidates []creditCandidate }](t,
		call(t, handler, "GET", coursePath+"/credits", "", alice.Token, 200))
	if len(options.Candidates) != 1 || options.Candidates[0].Source != "catalog" || options.Candidates[0].Value != 3 {
		t.Fatalf("expected a catalog candidate: %+v", options)
	}
	assertErrorCode(t, call(t, handler, "POST", coursePath+"/credits/confirm", `{"value":4,"source":"catalog"}`, alice.Token, 400), "VALIDATION_FAILED")
	assertErrorCode(t, call(t, handler, "POST", courses+"/"+calculusID+"/credits/confirm", `{"value":4,"source":"user"}`, alice.Token, 400), "VALIDATION_FAILED")
	confirmed := bodyAs[creditInfo](t, call(t, handler, "POST", coursePath+"/credits/confirm", `{"value":3,"source":"catalog"}`, alice.Token, 200))
	if confirmed.Status != "confirmed" || confirmed.Source != "catalog" || confirmed.Value == nil || *confirmed.Value != 3 {
		t.Fatalf("course credit did not confirm: %+v", confirmed)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, handler = openBingyanServer(t, filename, upstream.URL)
	if getCourses(alice.Token).Schedule[1].Credits.Status != "confirmed" {
		t.Fatal("connection and confirmed credit were lost after restart")
	}
	call(t, handler, "DELETE", connect, "", alice.Token, 204)
	if empty := getCourses(alice.Token); len(empty.Schedule) != 0 || len(empty.Completed) != 0 {
		t.Fatal("disconnect left personal course data accessible")
	}
	assertErrorCode(t, call(t, handler, "GET", coursePath+"/evaluation", "", alice.Token, 404), "NOT_FOUND")
	if grades := bodyAs[struct{ Items []json.RawMessage }](t,
		call(t, handler, "GET", "/api/v1/grades", "", alice.Token, 200)); len(grades.Items) != 1 {
		t.Fatal("disconnect or credit confirmation changed student-entered grades")
	}
	call(t, handler, "POST", connect, `{"apiKey":"`+aliceKey+`"}`, alice.Token, 200)
	if info := getCourses(alice.Token).Schedule[1].Credits; info.Value == nil || *info.Value != 3 || strings.TrimSpace(info.Source) != "catalog" {
		t.Fatal("reconnecting lost the student's explicit credit confirmation")
	}
}
