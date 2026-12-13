package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/config"
)

func TestAgentPlanningDraftsAndAuthorization(t *testing.T) {
	const academicData = `"academic":{"weighted":{"score":85,"credits":60,"courses":20},"precision":2,"policyId":"general","target":87,"policyLabel":"私人院系口径","inProgress":[{"id":"course-1","name":"PRIVATE_COURSE","credits":4},{"id":"course-2","name":"另一门","credits":2}]}`
	type upstreamMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type upstreamRequest struct {
		Messages []upstreamMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	requests := make(chan upstreamRequest, 12)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Title generation is asynchronous and uses a separate provider session.
		if strings.HasPrefix(r.Header.Get("X-OpenCode-Session"), "title-") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var request upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- request
		last := request.Messages[len(request.Messages)-1]
		var tools []map[string]any
		if last.Role == "user" {
			switch last.Content {
			case "推演":
				tools = []map[string]any{
					{"id": "summary", "type": "function", "function": map[string]string{"name": "get_academic_summary", "arguments": "{}"}},
					{"id": "scenario", "type": "function", "function": map[string]string{"name": "calculate_score_scenario", "arguments": `{"name":"单科推演","scores":[{"courseId":"course-1","score":90}]}`}},
				}
			case "备赛":
				tools = []map[string]any{{"id": "plan", "type": "function", "function": map[string]string{"name": "draft_competition_plan", "arguments": `{"id":"planning-2026"}`}}}
			}
		}
		msg := map[string]any{"role": "assistant", "content": "请核对当前结果"}
		if len(tools) > 0 {
			msg["tool_calls"] = tools
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	t.Cleanup(provider.Close)
	db, _ := openContractServer(t, filepath.Join(t.TempDir(), "ai-planning.db"))
	edition := planningEdition()
	now := time.Now().In(beijing)
	edition.Windows[0].ClosesAt = now.AddDate(0, 0, 12).Format(time.DateOnly)
	edition.Windows[1].ClosesAt = now.AddDate(0, 0, 9).Format(time.DateOnly)
	publishPlanEdition(t, db, edition)
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret,
		AI: config.AIConfig{APIKey: "fixture", Endpoint: provider.URL}},
		slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler
	alice := plannerToken(t, handler, "星伴甲")
	bob := plannerToken(t, handler, "星伴乙")
	scoreRequest := `{"message":"推演","sessionId":"planning",` + academicData + `}`
	type chatResult struct {
		aiDrafts
		HistoryProof string `json:"historyProof"`
	}
	denied := bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath, scoreRequest, alice, 200))
	first, second := <-requests, <-requests
	if denied.Scenario != nil || strings.Contains(string(first.Tools), "get_academic_summary") {
		t.Fatal("unauthorized account received academic tools")
	}
	if last := second.Messages[len(second.Messages)-1]; strings.Contains(last.Content, "PRIVATE_COURSE") || !strings.Contains(last.Content, "tool_unavailable") {
		t.Fatalf("unexpected tool result without consent: %+v", last)
	}

	call(t, handler, "PUT", aiConsentPath, `{"shareProfile":false,"shareCourses":true,"shareGrades":true,"shareSchedule":false}`, alice, 200)
	reply := bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath, scoreRequest, alice, 200))
	first, second = <-requests, <-requests
	summary := second.Messages[len(second.Messages)-2].Content
	if reply.Scenario == nil || reply.Scenario.ID == "" || math.Abs(reply.Scenario.Weighted-85.3125) > 1e-10 ||
		len(reply.Scenario.Courses) != 1 || !strings.Contains(summary, "PRIVATE_COURSE") ||
		strings.Contains(summary, "私人院系口径") || strings.Contains(summary, `"target"`) {
		t.Fatalf("unexpected authorized result: %+v / %s", reply.Scenario, summary)
	}
	const scenarioPath = "/api/v1/scenarios"
	type scenarioList struct{ Items []academic.Scenario }
	if existing := bodyAs[scenarioList](t, call(t, handler, "GET", scenarioPath, "", alice, 200)); len(existing.Items) != 0 {
		t.Fatal("model saved a scenario before confirmation")
	}
	save := fmt.Sprintf(`{"requestId":%q,"name":"单科推演","policyId":"general","courseIds":["course-1"],"expected":{"course-1":90}}`, reply.Scenario.ID)
	created := bodyAs[academic.Scenario](t, call(t, handler, "POST", scenarioPath, save, alice, 201))
	retried := bodyAs[academic.Scenario](t, call(t, handler, "POST", scenarioPath, save, alice, 201))
	if created.ID != retried.ID || len(retried.Expected) != 1 || retried.Expected["course-1"] != 90 {
		t.Fatalf("scenario replay changed the result: %+v / %+v", created, retried)
	}

	followup := fmt.Sprintf(`{"message":"接着说","sessionId":"planning","history":[{"message":"推演","reply":"请核对当前结果","proof":%q}]}`, reply.HistoryProof)
	call(t, handler, "POST", aiChatPath, followup, alice, 200)
	if result := <-requests; len(result.Messages) != 4 || result.Messages[2].Role != "assistant" {
		t.Fatalf("valid continuation discarded: %+v", result.Messages)
	}
	call(t, handler, "PUT", aiConsentPath, `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false}`, alice, 200)
	call(t, handler, "POST", aiChatPath, followup, alice, 200)
	if result := <-requests; len(result.Messages) != 2 {
		t.Fatalf("continuation remained active after revocation: %+v", result.Messages)
	}

	call(t, handler, "PUT", tasksPath, `{"tasks":[{"id":"manual","title":"我的任务","done":true}]}`, alice, 200)
	before := bodyAs[planResponse](t, call(t, handler, "GET", planPath, "", alice, 200))
	plan := bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath, `{"message":"备赛"}`, alice, 200)).Plan
	<-requests
	<-requests
	if plan == nil || len(plan.Tasks) != 2 || plan.WeeklyHours != nil {
		t.Fatalf("unexpected plan draft: %+v", plan)
	}
	if current := bodyAs[planResponse](t, call(t, handler, "GET", planPath, "", alice, 200)); len(current.Tasks) != 1 {
		t.Fatal("model appended tasks without confirmation")
	}
	appendBody, err := json.Marshal(map[string]any{"version": plan.Version, "tasks": plan.Tasks})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		saved := bodyAs[planResponse](t, call(t, handler, "POST", tasksPath, string(appendBody), alice, 200))
		if len(saved.Tasks) != 3 || saved.Tasks[0].ID != "manual" || !saved.Tasks[0].Done {
			t.Fatalf("append replaced existing tasks or duplicated the draft: %+v", saved.Tasks)
		}
	}
	stale := fmt.Sprintf(`{"tasks":[],"updatedAt":%q}`, before.UpdatedAt.Format(time.RFC3339Nano))
	assertErrorCode(t, call(t, handler, "PUT", tasksPath, stale, alice, 409), "PLAN_CHANGED")

	edition.Windows[0].ClosesAt = now.AddDate(0, 0, 14).Format(time.DateOnly)
	publishPlanEdition(t, db, edition)
	assertErrorCode(t, call(t, handler, "POST", tasksPath, string(appendBody), bob, 409), "PLAN_CHANGED")
	if current := bodyAs[planResponse](t, call(t, handler, "GET", planPath, "", bob, 200)); len(current.Tasks) != 0 {
		t.Fatal("a stale proposal modified the other account")
	}
}
