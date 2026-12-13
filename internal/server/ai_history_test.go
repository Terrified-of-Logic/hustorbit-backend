package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

func TestAgentUserInfoAndHistorySessions(t *testing.T) {
	type upstreamMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type upstreamRequest struct {
		Messages []upstreamMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	type captured struct {
		upstreamRequest
		session string
	}
	requests := make(chan captured, 16)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Title generation is asynchronous and uses a separate provider session.
		if strings.HasPrefix(r.Header.Get("X-OpenCode-Session"), "title-") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var request upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode upstream request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- captured{request, r.Header.Get("X-OpenCode-Session")}
		last := request.Messages[len(request.Messages)-1]
		message := map[string]any{"role": "assistant", "content": "收到"}
		if last.Role == "user" && strings.HasPrefix(last.Content, "who") {
			message = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"id": "call_user", "type": "function",
				"function": map[string]any{"name": "get_user_info", "arguments": "{}"},
			}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message}}})
	}))
	t.Cleanup(provider.Close)
	db, _ := openContractServer(t, filepath.Join(t.TempDir(), "ai-history.db"))
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret,
		AI: config.AIConfig{APIKey: "fixture", Endpoint: provider.URL}},
		slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler
	alice := plannerToken(t, handler, "历史甲")
	bob := plannerToken(t, handler, "历史乙")
	call(t, handler, "PUT", "/api/v1/profile",
		`{"college":"ALICE_ONLY","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`, alice, 200)
	call(t, handler, "PUT", aiConsentPath,
		`{"shareProfile":true,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":false}`, alice, 200)

	type agentSource struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	type chatResult struct {
		Answer    string `json:"answer"`
		SessionID string `json:"sessionId"`
	}
	type message struct {
		MessageID string        `json:"messageId"`
		Message   string        `json:"message"`
		Reply     string        `json:"reply"`
		Sources   []agentSource `json:"sources"`
		CreatedAt time.Time     `json:"createdAt"`
	}
	type sessionDetail struct {
		SessionID string    `json:"sessionId"`
		Items     []message `json:"items"`
	}
	type sessionList struct {
		Items []store.AIChatSession `json:"items"`
	}

	first := bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath,
		`{"message":"who","sessionId":"history-1","messageId":"m1"}`, alice, 200))
	callTool, callResult := <-requests, <-requests
	if first.Answer != "收到" || !strings.Contains(string(callTool.Tools), `"get_user_info"`) {
		t.Fatalf("user info tool was not offered: %s", callTool.Tools)
	}
	result := callResult.Messages[len(callResult.Messages)-1]
	if result.Role != "tool" || !strings.Contains(result.Content, "历史甲") || !strings.Contains(result.Content, "ALICE_ONLY") {
		t.Fatalf("user info was not returned: %+v", result)
	}

	sessions := bodyAs[sessionList](t, call(t, handler, "GET", "/api/v1/ai/sessions", "", alice, 200))
	if len(sessions.Items) != 1 || sessions.Items[0].SessionID != "history-1" || sessions.Items[0].Title != "who" || sessions.Items[0].Turns != 1 {
		t.Fatalf("unexpected session list: %+v", sessions.Items)
	}
	detail := bodyAs[sessionDetail](t, call(t, handler, "GET", "/api/v1/ai/sessions/history-1", "", alice, 200))
	if detail.SessionID != "history-1" || len(detail.Items) != 1 || detail.Items[0].MessageID != "m1" ||
		detail.Items[0].Message != "who" || detail.Items[0].Reply != "收到" || detail.Items[0].Sources == nil {
		t.Fatalf("unexpected stored turn: %+v", detail)
	}
	if other := bodyAs[sessionList](t, call(t, handler, "GET", "/api/v1/ai/sessions", "", bob, 200)); len(other.Items) != 0 {
		t.Fatalf("another account saw the session: %+v", other.Items)
	}

	call(t, handler, "POST", aiChatPath, `{"message":"follow","sessionId":"history-1","messageId":"m2"}`, alice, 200)
	follow := <-requests
	if len(follow.Messages) != 4 || follow.Messages[1].Content != "who" ||
		follow.Messages[2].Role != "assistant" || follow.Messages[2].Content != "收到" || follow.Messages[3].Content != "follow" {
		t.Fatalf("stored history was not replayed: %+v", follow.Messages)
	}
	detail = bodyAs[sessionDetail](t, call(t, handler, "GET", "/api/v1/ai/sessions/history-1", "", alice, 200))
	if len(detail.Items) != 2 || detail.Items[1].MessageID != "m2" {
		t.Fatalf("follow-up was not stored: %+v", detail.Items)
	}
	if sessions = bodyAs[sessionList](t, call(t, handler, "GET", "/api/v1/ai/sessions", "", alice, 200)); sessions.Items[0].Turns != 2 {
		t.Fatalf("session turn count was not updated: %+v", sessions.Items)
	}

	call(t, handler, "DELETE", "/api/v1/ai/sessions/history-1", "", alice, 204)
	if sessions = bodyAs[sessionList](t, call(t, handler, "GET", "/api/v1/ai/sessions", "", alice, 200)); len(sessions.Items) != 0 {
		t.Fatalf("deleted session was still listed: %+v", sessions.Items)
	}
	detail = bodyAs[sessionDetail](t, call(t, handler, "GET", "/api/v1/ai/sessions/history-1", "", alice, 200))
	if len(detail.Items) != 0 {
		t.Fatalf("turns survived deletion: %+v", detail.Items)
	}

	call(t, handler, "PUT", aiConsentPath,
		`{"shareProfile":true,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"personalization":false,"extractProfile":false}`, alice, 200)
	bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath, `{"message":"who","sessionId":"history-2"}`, alice, 200))
	withoutPersonalization := (<-requests).upstreamRequest
	<-requests
	if strings.Contains(string(withoutPersonalization.Tools), `"get_user_info"`) {
		t.Fatalf("personal tools survived personalization opt-out: %s", withoutPersonalization.Tools)
	}

	call(t, handler, "PUT", aiConsentPath,
		`{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"personalization":true,"extractProfile":false}`, alice, 200)
	bodyAs[chatResult](t, call(t, handler, "POST", aiChatPath, `{"message":"who-unauthorized","sessionId":"history-3"}`, alice, 200))
	<-requests
	unauthorized := (<-requests).upstreamRequest
	result = unauthorized.Messages[len(unauthorized.Messages)-1]
	if result.Role != "tool" || !strings.Contains(result.Content, "历史甲") ||
		strings.Contains(result.Content, "ALICE_ONLY") || !strings.Contains(result.Content, `"profileAuthorized":false`) {
		t.Fatalf("profile leaked without authorization: %+v", result)
	}

	export := call(t, handler, "GET", "/api/v1/me/data/export", "", alice, 200)
	if !strings.Contains(export.Body.String(), `"chatTurns"`) || !strings.Contains(export.Body.String(), "who-unauthorized") {
		t.Fatal("stored chat turns were missing from the data export")
	}
	call(t, handler, "DELETE", "/api/v1/me/data/conversations", "", alice, 204)
	if sessions = bodyAs[sessionList](t, call(t, handler, "GET", "/api/v1/ai/sessions", "", alice, 200)); len(sessions.Items) != 0 {
		t.Fatalf("conversations scope left stored sessions: %+v", sessions.Items)
	}
}
