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
	enableExtraction  = `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":true,"autoApplyProfile":false}`
	disableExtraction = `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":false}`
	extractionMessage = `{"message":"我以后每周能投入 5 小时，想学数据分析，我喜欢组队。","sessionId":"round-one","messageId":"message-one"}`
	extractionOutput  = `{"candidates":[
		{"field":"weeklyHours","op":"set","scope":"profile","value":5,"evidence":"每周能投入 5 小时"},
		{"field":"interests","op":"add","scope":"profile","value":["数据分析"],"evidence":"想学数据分析"},
		{"field":"teamPreference","op":"set","scope":"profile","value":"愿意组队","evidence":"我喜欢组队"},
		{"field":"major","op":"set","scope":"profile","value":"数学","evidence":"我喜欢组队"},
		{"field":"target","op":"set","scope":"profile","value":120,"evidence":"我喜欢组队"},
		{"field":"recommendationIntent","op":"set","scope":"profile","value":true,"evidence":"我明确想推免"}],
		"clarifications":[]}`
)

func mockExtractionProvider(t *testing.T, extract func(*http.Request) string) *httptest.Server {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model          string                `json:"model"`
			ResponseFormat struct{ Type string } `json:"response_format"`
			Messages       []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Model != "deepseek-v4.1-flash" {
			t.Error("unexpected extraction model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer := "收到"
		if input.ResponseFormat.Type == "json_object" {
			if len(input.Messages) != 2 || input.Messages[1].Role != "user" || !strings.Contains(input.Messages[1].Content, "每周能投入 5 小时") ||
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

type candidateList struct {
	Items          []store.ProfileCandidate     `json:"items"`
	Clarifications []store.ProfileClarification `json:"clarifications"`
	WeeklyHours    *float64                     `json:"weeklyHours"`
}

func readCandidates(t *testing.T, handler http.Handler, token string) candidateList {
	t.Helper()
	res := bodyAs[candidateList](t, call(t, handler, "GET", candidatesPath, "", token, 200))
	if res.Items == nil || res.Clarifications == nil {
		t.Fatal("expected JSON arrays of candidates and clarifications")
	}
	return res
}

func listCandidates(t *testing.T, handler http.Handler, token string) map[string]store.ProfileCandidate {
	t.Helper()
	res := readCandidates(t, handler, token)
	items := make(map[string]store.ProfileCandidate, len(res.Items))
	for _, item := range res.Items {
		items[item.Field+":"+item.Scope] = item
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
	call(t, srv.Handler, "PUT", aiConsentPath, disableExtraction, alice, 200)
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
	if len(items) != 3 || extracts.Load() != 1 || items["weeklyHours:profile"].Source != "ai" ||
		items["weeklyHours:profile"].SourceMessageID != "message-one" || items["interests:profile"].Op != "add" ||
		string(items["interests:profile"].Delta) != `["数据分析"]` || string(items["interests:profile"].Previous) != `["原有兴趣"]` ||
		string(items["interests:profile"].Value) != `["原有兴趣","数据分析"]` || string(items["weeklyHours:profile"].Previous) != `2` {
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
	acceptHours := candidatesPath + "/" + items["weeklyHours:profile"].ID + "/accept"
	assertErrorCode(t, call(t, srv.Handler, "POST", acceptHours, "", bob, 404), "NOT_FOUND")
	for range 2 {
		after := bodyAs[profileResponse](t, call(t, srv.Handler, "POST", acceptHours, "", alice, 200))
		if after.WeeklyHours == nil || *after.WeeklyHours != 5 || after.Meta["weeklyHours"].Source != "ai" {
			t.Fatalf("candidate was not confirmed with AI provenance: %+v", after)
		}
	}
	manual := strings.Replace(profile, `"weeklyHours":2`, `"weeklyHours":5,"teamPreference":"单人参赛"`, 1)
	call(t, srv.Handler, "PUT", "/api/v1/profile", manual, alice, 200)
	teamPath := candidatesPath + "/" + items["teamPreference:profile"].ID
	assertErrorCode(t, call(t, srv.Handler, "POST", teamPath+"/accept", "", alice, 409), "PROFILE_CANDIDATE_CONFLICT")
	call(t, srv.Handler, "DELETE", teamPath, "", alice, 204)
	call(t, srv.Handler, "POST", candidatesPath+"/"+items["interests:profile"].ID+"/accept", "", alice, 200)
	if actual := read(); actual.TeamPreference != "单人参赛" || len(actual.Interests) != 2 || actual.Meta["interests"].Source != "ai" {
		t.Fatalf("confirmation overwrote an unrelated manual edit: %+v", actual)
	}
	call(t, srv.Handler, "DELETE", "/api/v1/ai/chat/round-one", "", alice, 204)
	if len(listCandidates(t, srv.Handler, alice)) != 0 || *read().WeeklyHours != 5 {
		t.Fatal("deleting a chat affected confirmed preferences")
	}
}

// TestProfileCorrectionCandidates covers the three things the extractor used to
// get wrong: it could only add, it overwrote long-term hours with a one-week
// excuse, and it guessed when the message did not name a field.
func TestProfileCorrectionCandidates(t *testing.T) {
	answers := map[string]string{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ResponseFormat struct{ Type string } `json:"response_format"`
			Messages       []struct{ Role, Content string }
		}
		answer := "收到"
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error("unexpected extraction model request")
		} else if input.ResponseFormat.Type == "json_object" {
			answer = `{"candidates":[],"clarifications":[]}`
			if len(input.Messages) != 2 || input.Messages[0].Role != "system" || input.Messages[1].Role != "user" {
				t.Error("extractor did not receive instructions and one user message")
			} else {
				for message, stub := range answers {
					if strings.Contains(input.Messages[1].Content, message) {
						answer = stub
						break
					}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
			"role": "assistant", "content": answer,
		}}}})
	}))
	t.Cleanup(provider.Close)
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "corrections.db"), provider.URL)
	alice := plannerToken(t, srv.Handler, "纠正学生")
	call(t, srv.Handler, "PUT", "/api/v1/profile",
		`{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029,`+
			`"interests":["数模","算法"],"weeklyHours":10,"teamPreference":"都可以"}`, alice, 200)
	call(t, srv.Handler, "PUT", aiConsentPath, enableExtraction, alice, 200)

	answers["以后不做数模了"] = `{"candidates":[
		{"field":"interests","op":"remove","scope":"profile","value":["数模"],"evidence":"以后不做数模了"}],"clarifications":[]}`
	answers["这周只能拿两小时"] = `{"candidates":[
		{"field":"weeklyHours","op":"set","scope":"week","value":2,"evidence":"这周只能拿两小时"}],"clarifications":[]}`
	answers["对，改成两小时"] = `{"candidates":[],"clarifications":[
		{"question":"要把每周投入改成 2 小时，还是只改这周？","fields":["weeklyHours"],"evidence":"对，改成两小时"}]}`
	answers["以后改成两小时"] = `{"candidates":[
		{"field":"weeklyHours","op":"set","scope":"profile","value":2,"evidence":"以后改成两小时"},
		{"field":"interests","op":"add","scope":"week","value":["超算"],"evidence":"以后改成两小时"}],"clarifications":[]}`
	for i, message := range []string{"以后不做数模了", "这周只能拿两小时", "对，改成两小时", "以后改成两小时"} {
		body, err := json.Marshal(map[string]string{"message": message, "sessionId": "corrections", "messageId": "m" + string(rune('1'+i))})
		if err != nil {
			t.Fatal(err)
		}
		call(t, srv.Handler, "POST", aiChatPath, string(body), alice, 200)
		if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
			t.Fatalf("%q was not processed: %v", message, err)
		}
	}

	listed := readCandidates(t, srv.Handler, alice)
	items := map[string]store.ProfileCandidate{}
	for _, item := range listed.Items {
		items[item.Field+":"+item.Scope] = item
	}
	remove, ok := items["interests:profile"]
	if !ok || remove.Op != "remove" || string(remove.Delta) != `["数模"]` ||
		string(remove.Previous) != `["数模","算法"]` || string(remove.Value) != `["算法"]` {
		t.Fatalf("removal candidate: %+v", items)
	}
	week, ok := items["weeklyHours:week"]
	if !ok || week.Op != "set" || week.WeekStart == nil || string(week.Value) != `2` ||
		string(week.Previous) != `10` {
		t.Fatalf("week candidate: %+v", items)
	}
	longTerm, ok := items["weeklyHours:profile"]
	if !ok || longTerm.Op != "set" || string(longTerm.Value) != `2` || string(longTerm.Previous) != `10` {
		t.Fatalf("long-term candidate: %+v", items)
	}
	if _, ok := items["interests:week"]; ok {
		t.Fatal("a week-scoped candidate was accepted for a list field")
	}
	if len(listed.Clarifications) != 1 || listed.Clarifications[0].Question != "要把每周投入改成 2 小时，还是只改这周？" ||
		len(listed.Clarifications[0].Fields) != 1 || listed.Clarifications[0].Fields[0] != "weeklyHours" ||
		listed.Clarifications[0].SourceMessageID != "m3" {
		t.Fatalf("ambiguous statement must become a question, not a guess: %+v", listed.Clarifications)
	}
	if listed.WeeklyHours == nil || *listed.WeeklyHours != 10 {
		t.Fatalf("pending candidates changed the effective hours: %+v", listed.WeeklyHours)
	}

	// Accepting the one-week override changes this week's advice only.
	call(t, srv.Handler, "POST", candidatesPath+"/"+week.ID+"/accept", "", alice, 200)
	after := readCandidates(t, srv.Handler, alice)
	if after.WeeklyHours == nil || *after.WeeklyHours != 2 {
		t.Fatalf("week override did not apply: %+v", after.WeeklyHours)
	}
	profile := bodyAs[struct{ Profile profileResponse }](t, call(t, srv.Handler, "GET", "/api/v1/me", "", alice, 200)).Profile
	if profile.WeeklyHours == nil || *profile.WeeklyHours != 10 || len(profile.Interests) != 2 {
		t.Fatalf("week override touched the long-term profile: %+v", profile)
	}
	// The long-term candidate was queued against the old value; it still applies
	// because the week override does not bump the weekly_hours field version.
	call(t, srv.Handler, "POST", candidatesPath+"/"+longTerm.ID+"/accept", "", alice, 200)
	profile = bodyAs[struct{ Profile profileResponse }](t, call(t, srv.Handler, "GET", "/api/v1/me", "", alice, 200)).Profile
	if profile.WeeklyHours == nil || *profile.WeeklyHours != 2 {
		t.Fatalf("long-term candidate did not apply: %+v", profile)
	}
	call(t, srv.Handler, "POST", candidatesPath+"/"+remove.ID+"/accept", "", alice, 200)
	profile = bodyAs[struct{ Profile profileResponse }](t, call(t, srv.Handler, "GET", "/api/v1/me", "", alice, 200)).Profile
	if len(profile.Interests) != 1 || profile.Interests[0] != "算法" {
		t.Fatalf("removal candidate did not apply: %+v", profile.Interests)
	}
	call(t, srv.Handler, "DELETE", "/api/v1/profile/clarifications/"+listed.Clarifications[0].ID, "", alice, 204)
	if got := readCandidates(t, srv.Handler, alice); len(got.Clarifications) != 0 {
		t.Fatalf("clarification was not dismissed: %+v", got.Clarifications)
	}
	assertErrorCode(t, call(t, srv.Handler, "DELETE", "/api/v1/profile/clarifications/absent", "", alice, 404), "NOT_FOUND")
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

func TestDefaultProfileExtractionAppliesUnambiguousPreferences(t *testing.T) {
	provider := mockExtractionProvider(t, func(*http.Request) string { return extractionOutput })
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "automatic-profile.db"), provider.URL)
	handler := srv.Handler
	token := plannerToken(t, handler, "默认画像")
	defaults := bodyAs[store.AIConsent](t, call(t, handler, "GET", aiConsentPath, "", token, 200))
	if defaults != (store.AIConsent{ShareProfile: true, ExtractProfile: true, AutoApplyProfile: true}) {
		t.Fatalf("incorrect profile defaults: %+v", defaults)
	}
	const profile = `{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029,"interests":["原有兴趣"],"weeklyHours":2}`
	before := bodyAs[profileResponse](t, call(t, handler, "PUT", "/api/v1/profile", profile, token, 200))
	call(t, handler, "POST", aiChatPath, extractionMessage, token, 200)
	if items := listCandidates(t, handler, token); len(items) != 0 {
		t.Fatalf("chat waited for the extractor: %+v", items)
	}
	if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
		t.Fatalf("default message was not processed: %v, %v", processed, err)
	}
	state := bodyAs[struct {
		Profile *profileResponse         `json:"profile"`
		Items   []store.ProfileCandidate `json:"items"`
	}](t, call(t, handler, "GET", candidatesPath+"?afterVersion=1", "", token, 200))
	if state.Profile == nil || state.Profile.Version != before.Version+1 ||
		state.Profile.TeamPreference != "愿意组队" || !state.Profile.Meta["teamPreference"].Automatic ||
		state.Profile.Meta["teamPreference"].ConfirmedAt != nil || state.Profile.Meta["teamPreference"].UpdatedAt == nil ||
		state.Profile.WeeklyHours == nil || *state.Profile.WeeklyHours != 2 || len(state.Profile.Interests) != 1 ||
		state.Profile.Target != nil || state.Profile.RecommendationIntent != nil || len(state.Items) != 2 {
		t.Fatalf("automatic change or guarded preferences differed: %+v, candidates=%+v", state.Profile, state.Items)
	}
	const staleForm = `{"profileVersion":1,"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`
	assertErrorCode(t, call(t, handler, "PUT", "/api/v1/profile", staleForm, token, 409), "PROFILE_CHANGED")
	same := bodyAs[struct{ Profile *profileResponse }](t,
		call(t, handler, "GET", candidatesPath+"?afterVersion=2", "", token, 200))
	if same.Profile != nil {
		t.Fatal("unmodified profile was returned on every poll")
	}
	reverted := bodyAs[struct{ Profile profileResponse }](t,
		call(t, handler, "POST", "/api/v1/profile/fields/teamPreference/revert", "", token, 200))
	if reverted.Profile.TeamPreference != "" {
		t.Fatalf("automatic preference could not be undone: %+v", reverted.Profile)
	}
	call(t, handler, "POST", aiChatPath, strings.Replace(extractionMessage, "message-one", "message-two", 1), token, 200)
	if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
		t.Fatalf("second message was not processed: %v, %v", processed, err)
	}
	afterUndo := bodyAs[struct{ Profile profileResponse }](t, call(t, handler, "GET", "/api/v1/me", "", token, 200))
	if afterUndo.Profile.TeamPreference != "" {
		t.Fatalf("background extraction replaced a value the user restored: %+v", afterUndo.Profile)
	}
}

func TestAutomaticProfileUpdateHonorsBothQueuedAndCurrentSettings(t *testing.T) {
	provider := mockExtractionProvider(t, func(*http.Request) string { return extractionOutput })
	_, srv := openExtractionServer(t, filepath.Join(t.TempDir(), "automatic-setting.db"), provider.URL)
	const profile = `{"college":"物理学院","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`
	for _, setting := range []struct {
		name, before, after string
	}{
		{"关闭后", `true`, `false`},
		{"开启前", `false`, `true`},
	} {
		t.Run(setting.name, func(t *testing.T) {
			h := srv.Handler
			token := plannerToken(t, h, setting.name)
			call(t, h, "PUT", "/api/v1/profile", profile, token, 200)
			set := func(value string) {
				t.Helper()
				payload := `{"shareProfile":true,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"autoApplyProfile":` + value + `}`
				call(t, h, "PUT", aiConsentPath, payload, token, 200)
			}
			set(setting.before)
			call(t, h, "POST", aiChatPath, extractionMessage, token, 200)
			set(setting.after)
			if processed, err := srv.api.processExtraction(t.Context()); err != nil || !processed {
				t.Fatalf("queued suggestion was lost: %v, %v", processed, err)
			}
			me := bodyAs[struct{ Profile profileResponse }](t, call(t, h, "GET", "/api/v1/me", "", token, 200))
			if me.Profile.WeeklyHours != nil || len(listCandidates(t, h, token)) != 3 {
				t.Fatalf("queued job unexpectedly auto-applied: %+v", me.Profile)
			}
		})
	}
}
