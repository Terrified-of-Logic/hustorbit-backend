package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

const (
	candidatesPath    = "/api/v1/profile/candidates"
	enableExtraction  = `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":true}`
	disableExtraction = `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":false}`
	extractionMessage = `{"message":"我以后每周能投入 5 小时，想学数据分析，我喜欢组队。","sessionId":"round-one","messageId":"message-one"}`
	extractionOutput  = `{"candidates":[
		{"field":"weeklyHours","value":5,"evidence":"每周能投入 5 小时"},
		{"field":"interests","value":["数据分析"],"evidence":"想学数据分析"},
		{"field":"teamPreference","value":"愿意组队","evidence":"我喜欢组队"},
		{"field":"major","value":"数学","evidence":"我喜欢组队"},
		{"field":"target","value":120,"evidence":"我喜欢组队"},
		{"field":"recommendationIntent","value":true,"evidence":"我明确想推免"}]}`
)

func mockExtractionProvider(t *testing.T, extract func(*http.Request) string) *httptest.Server {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model          string                `json:"model"`
			ResponseFormat struct{ Type string } `json:"response_format"`
			Messages       []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Model != "deepseek-v4.1-flash" || len(input.Messages) != 2 {
			t.Error("unexpected extraction model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer := "收到"
		if input.ResponseFormat.Type == "json_object" {
			if input.Messages[1].Role != "user" || !strings.Contains(input.Messages[1].Content, "每周能投入 5 小时") ||
				strings.Contains(input.Messages[1].Content, "原有兴趣") || !strings.Contains(input.Messages[0].Content, "JSON") {
				t.Error("extractor did not receive just the user message and instructions")
			}
			answer = extract(r)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
			"role": "assistant", "content": answer,
		}}}})
	}))
	t.Cleanup(provider.Close)
	return provider
}

func openExtractionServer(t *testing.T, path, endpoint string) (*store.Store, *Server) {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret,
		AI: config.AIConfig{APIKey: "test-key", Endpoint: endpoint}}, slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	return db, srv
}

func listCandidates(t *testing.T, handler http.Handler, token string) map[string]store.ProfileCandidate {
	t.Helper()
	res := bodyAs[struct{ Items []store.ProfileCandidate }](t, call(t, handler, "GET", candidatesPath, "", token, 200))
	if res.Items == nil {
		t.Fatal("expected a JSON array of candidates")
	}
	items := make(map[string]store.ProfileCandidate, len(res.Items))
	for _, item := range res.Items {
		items[item.Field] = item
	}
	return items
}

func TestAsyncProfileExtractionAndConfirmation(t *testing.T) {
	var extracts atomic.Int32
	provider := mockExtractionProvider(t, func(*http.Request) string {
		extracts.Add(1)
		return extractionOutput
	})
	path := filepath.Join(t.TempDir(), "profile-extraction.db")
	db, srv := openExtractionServer(t, path, provider.URL)
	alice, bob := plannerToken(t, srv.Handler, "提取甲"), plannerToken(t, srv.Handler, "提取乙")
	assertErrorCode(t, call(t, srv.Handler, "GET", candidatesPath, "", "", 401), "AUTH_REQUIRED")
	const profile = `{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029,"interests":["原有兴趣"],"weeklyHours":2}`
	call(t, srv.Handler, "PUT", "/api/v1/profile", profile, alice, 200)
	call(t, srv.Handler, "POST", aiChatPath, extractionMessage, alice, 200)
	if processed, err := srv.api.processExtraction(t.Context()); err != nil || processed {
		t.Fatalf("message was queued without permission: processed=%v, err=%v", processed, err)
	}
	consent := bodyAs[store.AIConsent](t, call(t, srv.Handler, "PUT", aiConsentPath, enableExtraction, alice, 200))
	if !consent.ExtractProfile || consent.ShareProfile {
		t.Fatalf("extraction consent must be independent of agent profile sharing: %+v", consent)
	}
	for range 2 {
		answer := bodyAs[struct{ MessageID string }](t, call(t, srv.Handler, "POST", aiChatPath, extractionMessage, alice, 200))
		if answer.MessageID != "message-one" {
			t.Fatalf("chat lost client message ID: %+v", answer)
		}
	}
	if len(listCandidates(t, srv.Handler, alice)) != 0 || extracts.Load() != 0 {
		t.Fatal("chat extracted a profile synchronously")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, srv = openExtractionServer(t, path, provider.URL)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.RunProfileExtraction(ctx)
	}()
	defer func() { cancel(); <-done }()
	var items map[string]store.ProfileCandidate
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		items = listCandidates(t, srv.Handler, alice)
		if len(items) != 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(items) != 3 || extracts.Load() != 1 || items["weeklyHours"].Source != "ai" || items["weeklyHours"].SourceMessageID != "message-one" ||
		string(items["interests"].Value) != `["原有兴趣","数据分析"]` {
		t.Fatalf("unexpected candidates: %+v; model calls=%d", items, extracts.Load())
	}
	if len(listCandidates(t, srv.Handler, bob)) != 0 {
		t.Fatal("another user can see candidates")
	}
	read := func() profileResponse {
		t.Helper()
		return bodyAs[struct{ Profile profileResponse }](t, call(t, srv.Handler, "GET", "/api/v1/me", "", alice, 200)).Profile
	}
	if before := read(); before.WeeklyHours == nil || *before.WeeklyHours != 2 || len(before.Interests) != 1 {
		t.Fatalf("candidate changed the confirmed profile: %+v", before)
	}
	acceptHours := candidatesPath + "/" + items["weeklyHours"].ID + "/accept"
	assertErrorCode(t, call(t, srv.Handler, "POST", acceptHours, "", bob, 404), "NOT_FOUND")
	for range 2 {
		after := bodyAs[profileResponse](t, call(t, srv.Handler, "POST", acceptHours, "", alice, 200))
		if after.WeeklyHours == nil || *after.WeeklyHours != 5 || after.Meta["weeklyHours"].Source != "ai" {
			t.Fatalf("candidate was not confirmed with AI provenance: %+v", after)
		}
	}
	manual := strings.Replace(profile, `"weeklyHours":2`, `"weeklyHours":5,"teamPreference":"单人参赛"`, 1)
	call(t, srv.Handler, "PUT", "/api/v1/profile", manual, alice, 200)
	teamPath := candidatesPath + "/" + items["teamPreference"].ID
	assertErrorCode(t, call(t, srv.Handler, "POST", teamPath+"/accept", "", alice, 409), "PROFILE_CANDIDATE_CONFLICT")
	call(t, srv.Handler, "DELETE", teamPath, "", alice, 204)
	call(t, srv.Handler, "POST", candidatesPath+"/"+items["interests"].ID+"/accept", "", alice, 200)
	if actual := read(); actual.TeamPreference != "单人参赛" || len(actual.Interests) != 2 || actual.Meta["interests"].Source != "ai" {
		t.Fatalf("confirmation overwrote an unrelated manual edit: %+v", actual)
	}
	call(t, srv.Handler, "DELETE", "/api/v1/ai/chat/round-one", "", alice, 204)
	if len(listCandidates(t, srv.Handler, alice)) != 0 || *read().WeeklyHours != 5 {
		t.Fatal("deleting a chat affected confirmed preferences")
	}
}

func TestRevokingExtractionDuringModelCall(t *testing.T) {
	called := make(chan struct{}, 1)
	finish := make(chan struct{})
	provider := mockExtractionProvider(t, func(r *http.Request) string {
		called <- struct{}{}
		select {
		case <-finish:
		case <-r.Context().Done():
		}
		return extractionOutput
	})
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "revoked.db"), provider.URL)
	alice := plannerToken(t, srv.Handler, "撤回提取")
	call(t, srv.Handler, "PUT", aiConsentPath, enableExtraction, alice, 200)
	call(t, srv.Handler, "POST", aiChatPath, extractionMessage, alice, 200)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := srv.api.processExtraction(ctx)
		result <- err
	}()
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start the model call")
	}
	call(t, srv.Handler, "PUT", aiConsentPath, disableExtraction, alice, 200)
	call(t, srv.Handler, "PUT", aiConsentPath, enableExtraction, alice, 200)
	close(finish)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not finish")
	}
	if len(listCandidates(t, srv.Handler, alice)) != 0 {
		t.Fatal("an in-flight result survived revocation")
	}
	if processed, err := srv.api.processExtraction(t.Context()); err != nil || processed {
		t.Fatalf("a revoked job was left in the queue: processed=%v, err=%v", processed, err)
	}
}
