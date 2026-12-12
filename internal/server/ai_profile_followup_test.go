package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"hustorbit-backend/internal/agent"
)

func TestChatAsksForMissingProfileAndUsesShortAnswer(t *testing.T) {
	var gotContext atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ResponseFormat struct{ Type string } `json:"response_format"`
			Messages       []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("decode provider request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer := "可以一起梳理。"
		if input.ResponseFormat.Type == "json_object" {
			answer = `{"candidates":[],"clarifications":[]}`
			if input.Messages[len(input.Messages)-1].Content == "考虑" {
				if len(input.Messages) == 4 && input.Messages[1].Role == "user" && input.Messages[2].Role == "assistant" &&
					strings.Contains(input.Messages[2].Content, "推免") {
					gotContext.Store(true)
				}
				answer = `{"candidates":[{"field":"recommendationIntent","op":"set","scope":"profile","value":true,"evidence":"考虑"}],"clarifications":[]}`
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": map[string]string{"role": "assistant", "content": answer}},
		}})
	}))
	t.Cleanup(provider.Close)
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "followup.db"), provider.URL)
	token := plannerToken(t, srv.Handler, "画像对话")
	call(t, srv.Handler, "PUT", "/api/v1/profile",
		`{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029,"interests":["数模"],"weeklyHours":4}`, token, 200)
	first := bodyAs[agent.Answer](t, call(t, srv.Handler, "POST", aiChatPath,
		`{"sessionId":"guide","messageId":"first","message":"帮我补全画像"}`, token, 200))
	if question := lastProfileQuestion(first.Text); !strings.Contains(question, "推免") {
		t.Fatalf("missing profile follow-up: %q", first.Text)
	}
	call(t, srv.Handler, "POST", aiChatPath, `{"sessionId":"guide","messageId":"second","message":"考虑"}`, token, 200)
	for range 2 {
		if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
			t.Fatalf("profile extraction did not run: %v %v", processed, err)
		}
	}
	me := bodyAs[struct{ Profile profileResponse }](t, call(t, srv.Handler, "GET", "/api/v1/me", "", token, 200))
	if !gotContext.Load() || me.Profile.RecommendationIntent == nil || !*me.Profile.RecommendationIntent {
		t.Fatalf("short answer did not update the missing field: context=%v, intent=%v", gotContext.Load(), me.Profile.RecommendationIntent)
	}
}

// A choice only makes sense alongside the earlier ordered options, even when
// the immediately preceding reply does not repeat them.
func TestProfileExtractionUsesEarlierOptions(t *testing.T) {
	var sawContext atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ResponseFormat struct{ Type string } `json:"response_format"`
			Messages       []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		latest := request.Messages[len(request.Messages)-1].Content
		answer := "请按你的偏好选择。"
		if latest == "想提升哪门课" {
			answer = "可以选 1. 操作系统，2. 数据结构。"
		}
		if request.ResponseFormat.Type == "json_object" {
			answer = `{"candidates":[],"clarifications":[]}`
			switch latest {
			case "选第二个，加入想提升的课程":
				if len(request.Messages) == 6 && request.Messages[1].Content == "想提升哪门课" &&
					strings.Contains(request.Messages[2].Content, "2. 数据结构") {
					sawContext.Store(true)
					answer = `{"candidates":[{"field":"improveCourses","op":"add","scope":"profile","value":["数据结构"],"evidence":"选第二个，加入想提升的课程"}],"clarifications":[]}`
				}
			case "第二个链接打不开":
				// A spurious broad clarification from the upstream should never reach the profile.
				answer = `{"candidates":[],"clarifications":[{"question":"第二个是哪个偏好？","fields":["interests","weeklyHours","improveCourses"],"evidence":"第二个"}]}`
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": map[string]string{"role": "assistant", "content": answer}},
		}})
	}))
	t.Cleanup(provider.Close)
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "conversation-context.db"), provider.URL)
	token := plannerToken(t, srv.Handler, "多轮画像")
	call(t, srv.Handler, "PUT", "/api/v1/profile",
		`{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`, token, 200)
	call(t, srv.Handler, "PUT", aiConsentPath, enableExtraction, token, 200)
	for _, input := range []struct{ id, message string }{
		{"m1", "想提升哪门课"},
		{"m2", "让我想想"},
		{"m3", "选第二个，加入想提升的课程"},
		{"m4", "第二个链接打不开"},
	} {
		body, err := json.Marshal(map[string]string{"sessionId": "earlier-options", "messageId": input.id, "message": input.message})
		if err != nil {
			t.Fatal(err)
		}
		call(t, srv.Handler, "POST", aiChatPath, string(body), token, 200)
		if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
			t.Fatalf("profile extraction did not process %s: %v %v", input.id, processed, err)
		}
	}
	items := readCandidates(t, srv.Handler, token)
	if !sawContext.Load() || len(items.Items) != 1 || items.Items[0].Field != "improveCourses" ||
		string(items.Items[0].Delta) != `["数据结构"]` || len(items.Clarifications) != 0 {
		t.Fatalf("context or field isolation failed: %+v", items)
	}
}
