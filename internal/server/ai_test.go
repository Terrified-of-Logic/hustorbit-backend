package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

const (
	aiConsentPath = "/api/v1/ai/consent"
	aiChatPath    = "/api/v1/ai/chat"
	profileOnly   = `{"shareProfile":true,"shareCourses":false,"shareGrades":false,"shareSchedule":false}`
)

func TestAIConsentPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consent.db")
	db, handler := openContractServer(t, path)
	alice := plannerToken(t, handler, "授权甲")
	bob := plannerToken(t, handler, "授权乙")
	assertErrorCode(t, call(t, handler, "GET", aiConsentPath, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "PUT", aiConsentPath, `{"shareProfile":true}`, alice, 400), "VALIDATION_FAILED")
	assertErrorCode(t, call(t, handler, "POST", aiChatPath, `{"message":"测试"}`, alice, 503), "AI_UNAVAILABLE")
	defaultConsent := store.AIConsent{ShareProfile: true, ExtractProfile: true, AutoApplyProfile: true}
	if consent := bodyAs[store.AIConsent](t, call(t, handler, "GET", aiConsentPath, "", alice, 200)); consent != defaultConsent {
		t.Fatalf("unexpected new account defaults: %+v", consent)
	}
	const request = `{"shareProfile":true,"shareCourses":true,"shareGrades":false,"shareSchedule":true,"personalization":false}`
	want := store.AIConsent{ShareProfile: true, ShareCourses: true, ShareSchedule: true, ExtractProfile: true, AutoApplyProfile: true}
	if consent := bodyAs[store.AIConsent](t, call(t, handler, "PUT", aiConsentPath, request, alice, 200)); consent != want {
		t.Fatalf("consent = %+v, want %+v", consent, want)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = openContractServer(t, path)
	read := func(token string) store.AISettings {
		t.Helper()
		return bodyAs[store.AISettings](t, call(t, handler, "GET", "/api/v1/me", "", token, 200))
	}
	if got := read(alice); got.Consent != want || got.Personalization {
		t.Fatalf("settings not persisted in /me: %+v", got)
	}
	if got := read(bob); got.Consent != defaultConsent {
		t.Fatalf("another account's consent was exposed: %+v", got)
	}
	call(t, handler, "PUT", aiConsentPath, profileOnly, alice, 200)
	if got := read(alice); got.Consent != defaultConsent || got.Personalization {
		t.Fatalf("consent replacement changed personalization: %+v", got)
	}
}

func TestAgentUsesOnlyAuthorizedContext(t *testing.T) {
	const key = "opencode-test-secret"
	type upstreamMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type request struct {
		Model    string            `json:"model"`
		Messages []upstreamMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	type captured struct {
		request
		session string
	}
	requests := make(chan captured, 12)
	revocations := make(chan func(), 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Title generation is asynchronous and uses a separate provider session.
		if strings.HasPrefix(r.Header.Get("X-OpenCode-Session"), "title-") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode upstream request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key ||
			r.UserAgent() != "hustorbit-agent/1.0" || req.Model != "deepseek-v4.1-flash" {
			t.Error("incorrect OpenCode Go request")
		}
		requests <- captured{req, r.Header.Get("X-OpenCode-Session")}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != "user" {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"测试回答","reasoning_content":"internal reasoning"}}]}`)
			return
		}
		switch {
		case strings.Contains(last.Content, "provider denies"):
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, key)
			return
		case strings.Contains(last.Content, "revoke now"):
			select {
			case revoke := <-revocations:
				revoke()
			default:
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"测试回答","reasoning_content":"internal reasoning"}}]}`)
			return
		case strings.Contains(last.Content, "policy lookup"):
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_2","type":"function","function":{"name":"find_policy_clauses","arguments":"{\"college\":\"物理学院\",\"cohort\":2027}"}}]}}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_profile_summary","arguments":"{}"}}]}}]}`)
		}
	}))
	t.Cleanup(provider.Close)
	db, _ := openContractServer(t, filepath.Join(t.TempDir(), "agent.db"))
	importTestAcademic(t, db)
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret,
		AI: config.AIConfig{APIKey: key, Endpoint: provider.URL + "/chat/completions"}},
		slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	register := func(nickname string) testAuthResult {
		t.Helper()
		return bodyAs[testAuthResult](t, call(t, srv.Handler, "POST", "/api/v1/auth/register",
			fmt.Sprintf(`{"nickname":%q,"password":"demo1234"}`, nickname), "", 201))
	}
	alice, bob := register("模型甲"), register("模型乙")
	call(t, srv.Handler, "PUT", "/api/v1/profile",
		`{"college":"ALICE_ONLY","major":"物理学","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`, alice.Token, 200)
	reply := func(token string, wantProfile bool) string {
		t.Helper()
		res := call(t, srv.Handler, "POST", aiChatPath, `{"message":"我的学院是什么","sessionId":"same"}`, token, 200)
		body := bodyAs[agent.Answer](t, res)
		if body.Text != "测试回答" || body.Sources == nil || strings.Contains(res.Body.String(), "internal reasoning") {
			t.Fatalf("unexpected response: %s", res.Body)
		}
		first, second := <-requests, <-requests
		if first.session == "" || first.session != second.session || first.session == "same" {
			t.Fatal("upstream session is not stable and scoped")
		}
		if strings.Contains(string(first.Tools), `"get_profile_summary"`) != wantProfile || strings.Contains(string(first.Tools), `"get_grade_summary"`) {
			t.Fatalf("tools do not reflect consent: %s", first.Tools)
		}
		result := second.Messages[len(second.Messages)-1].Content
		if strings.Contains(result, "ALICE_ONLY") != wantProfile || strings.Contains(result, "tool_unavailable") == wantProfile {
			t.Fatalf("unexpected tool result: %s", result)
		}
		return first.session
	}
	call(t, srv.Handler, "PUT", aiConsentPath, disableExtraction, alice.Token, 200)
	call(t, srv.Handler, "PUT", aiConsentPath, disableExtraction, bob.Token, 200)
	defaultSession := reply(alice.Token, false)
	call(t, srv.Handler, "PUT", aiConsentPath, profileOnly, alice.Token, 200)
	if privateSession, bobSession := reply(alice.Token, true), reply(bob.Token, false); privateSession == defaultSession || privateSession == bobSession || defaultSession == bobSession {
		t.Fatal("session ID was reused across accounts or authorization versions")
	}
	revocations <- func() {
		user, err := db.UserByKey(t.Context(), alice.Account.ID)
		if err == nil {
			_, err = db.SaveAISettings(t.Context(), user.ID, store.AIConsent{}, nil, nil, nil)
		}
		if err != nil {
			t.Errorf("revoke consent: %v", err)
		}
	}
	assertErrorCode(t, call(t, srv.Handler, "POST", aiChatPath, `{"message":"revoke now"}`, alice.Token, 409), "AI_CONSENT_CHANGED")
	<-requests
	if len(requests) != 0 {
		t.Fatal("agent sent another provider request after revocation")
	}
	publicAnswer := bodyAs[agent.Answer](t, call(t, srv.Handler, "POST", aiChatPath, `{"message":"policy lookup"}`, bob.Token, 200))
	if len(publicAnswer.Sources) != 1 || publicAnswer.Sources[0].URL != "https://example.edu/policy" {
		t.Fatalf("official source was lost: %+v", publicAnswer.Sources)
	}
	<-requests
	<-requests
	assertErrorCode(t, call(t, srv.Handler, "POST", aiChatPath, `{"message":"测试","apiKey":"user-key"}`, alice.Token, 400), "VALIDATION_FAILED")
	denied := call(t, srv.Handler, "POST", aiChatPath, `{"message":"provider denies"}`, alice.Token, 502)
	assertErrorCode(t, denied, "AI_PROVIDER_REJECTED")
	if strings.Contains(denied.Body.String(), key) {
		t.Fatal("provider returned a secret that was exposed to the browser")
	}
}
