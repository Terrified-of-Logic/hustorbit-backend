package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

const aliceKey = "byk_mock_alice_4XYZ"
const bobKey = "byk_mock_bob_8ABC"

func openBingyanServer(t *testing.T, path, origin string) (*store.Store, http.Handler) {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	srv, err := New(config.Config{
		Env: "production", JWTSecret: testSecret, BingyanBaseURL: origin,
		BingyanEncryptionKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32)),
	}, slog.New(slog.NewTextHandler(io.Discard, nil)), db)
	if err != nil {
		t.Fatal(err)
	}
	return db, srv.Handler
}

func registerBingyanUser(t *testing.T, handler http.Handler, nickname string) testAuthResult {
	t.Helper()
	body, err := json.Marshal(credentials{Nickname: nickname, Password: "fixture password"})
	if err != nil {
		t.Fatal(err)
	}
	return bodyAs[testAuthResult](t, call(t, handler, "POST", "/api/v1/auth/register", string(body), "", 201))
}

func mockJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func TestBingyanConnectionAndPassThrough(t *testing.T) {
	var mu sync.Mutex
	hits := make(map[string]int)
	var expired atomic.Bool
	var throttled atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		name := strings.TrimPrefix(auth, "Bearer ")
		mu.Lock()
		hits[name+" "+r.URL.Path+"?"+r.URL.RawQuery]++
		mu.Unlock()
		switch {
		case name == "byk_no_scope":
			mockJSON(w, 403, `{"error":{"code":"missing_scope","message":"not allowed","scope":"profile:self:read"}}`)
			return
		case name != aliceKey && name != bobKey || (expired.Load() && name == aliceKey):
			mockJSON(w, 401, `{"error":{"code":"invalid_api_key","message":"bad key"}}`)
			return
		case r.URL.Path == "/v1/me":
			mockJSON(w, 200, `{"nickname":"测试用户","campus":"主校区"}`)
			return
		case r.URL.Path == "/v1/hot/search" && throttled.Load():
			w.Header().Set("Retry-After", "42")
			mockJSON(w, 429, `{"error":{"code":"rate_limit_exceeded","message":"test"}}`)
			return
		}
		w.Header().Set("X-RateLimit-Remaining", "59")
		if name == aliceKey {
			mockJSON(w, 200, `{ "course_name": "alice", "has_more": false }`)
			return
		}
		mockJSON(w, 200, `{ "course_name": "bob", "has_more": false }`)
	}))
	t.Cleanup(upstream.Close)
	db, handler := openBingyanServer(t, filepath.Join(t.TempDir(), "test.db"), upstream.URL+"/v1")
	alice := registerBingyanUser(t, handler, "冰岩甲")
	bob := registerBingyanUser(t, handler, "冰岩乙")
	const connect = "/api/v1/bingyan/connect"
	const rawDetail = "/api/v1/bingyan/courses/detail?name=A%20B&teacher=X"
	assertErrorCode(t, call(t, handler, "GET", rawDetail, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "GET", rawDetail, "", alice.Token, 409), "BINGYAN_NOT_CONNECTED")
	assertErrorCode(t, call(t, handler, "POST", connect, `{"apiKey":"byk_invalid"}`, alice.Token, 400), "BINGYAN_KEY_INVALID")
	assertErrorCode(t, call(t, handler, "POST", connect, `{"apiKey":"byk_no_scope"}`, alice.Token, 403), "BINGYAN_SCOPE_MISSING")

	bind := func(key, token string) bindingResponse {
		t.Helper()
		return bodyAs[bindingResponse](t, call(t, handler, "POST", connect, `{"apiKey":"`+key+`"}`, token, 200))
	}
	connected := bind(aliceKey, alice.Token)
	if connected.Status != "connected" || connected.KeyMasked != "byk_****4XYZ" || connected.UpdatedAt == nil {
		t.Fatalf("invalid binding: %+v", connected)
	}
	bind(bobKey, bob.Token)
	user, err := db.UserByKey(t.Context(), alice.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := db.BingyanBinding(t.Context(), user.ID)
	if err != nil || len(saved.Cipher) == 0 || bytes.Contains(saved.Cipher, []byte(aliceKey)) {
		t.Fatal("SQLite binding did not persist an encrypted key")
	}
	paths := map[string]string{
		"/schedule/terms": "/v1/schedule/terms", "/schedule/terms/20261": "/v1/schedule/terms/20261",
		"/schedule/days": "/v1/schedule/days", "/courses/completed": "/v1/me/courses/completed",
		"/courses/search": "/v1/courses/search", "/courses/detail": "/v1/courses/detail",
		"/courses/reviews/review_123": "/v1/courses/reviews/review_123",
		"/wiki/search":                "/v1/wiki/search", "/wiki/pages/page1": "/v1/wiki/pages/page1",
		"/hot/posts": "/v1/hot/posts", "/hot/search": "/v1/hot/search",
	}
	for localPath, upstreamPath := range paths {
		res := call(t, handler, "GET", "/api/v1/bingyan"+localPath+"?q=A%20B&q=C", "", alice.Token, 200)
		if res.Body.String() != `{ "course_name": "alice", "has_more": false }` || res.Header().Get("X-RateLimit-Remaining") != "59" {
			t.Fatalf("passthrough changed the upstream body or headers: %s", res.Body)
		}
		mu.Lock()
		count := hits[aliceKey+" "+upstreamPath+"?q=A%20B&q=C"]
		mu.Unlock()
		if count != 1 {
			t.Fatalf("route %s was not sent upstream as expected", localPath)
		}
	}
	call(t, handler, "GET", "/api/v1/bingyan/me", "", alice.Token, 200)
	call(t, handler, "GET", rawDetail, "", alice.Token, 200)
	call(t, handler, "GET", rawDetail, "", alice.Token, 200)
	res := call(t, handler, "GET", rawDetail, "", bob.Token, 200)
	if !strings.Contains(res.Body.String(), "bob") {
		t.Fatal("one account received another account's cached response")
	}
	mu.Lock()
	count := hits[aliceKey+" /v1/courses/detail?name=A%20B&teacher=X"]
	mu.Unlock()
	if count != 1 {
		t.Fatalf("fresh response was not reused: %d calls", count)
	}

	throttled.Store(true)
	hot := "/api/v1/bingyan/hot/search?q=limited"
	res = call(t, handler, "GET", hot, "", alice.Token, 429)
	assertErrorCode(t, res, "BINGYAN_RATE_LIMITED")
	if res.Header().Get("Retry-After") != "42" {
		t.Fatal("Retry-After was lost")
	}
	if err := db.SaveBingyanResponse(t.Context(), saved, "/v1/hot/search/?q=limited",
		[]byte(`{"items":[]}`), time.Now().Add(-16*time.Minute), 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	stale := bodyAs[struct {
		Stale  bool
		Notice bingyanNotice
	}](t, call(t, handler, "GET", hot, "", alice.Token, 200))
	if !stale.Stale || stale.Notice.Code != "BINGYAN_RATE_LIMITED" {
		t.Fatalf("expected stale fallback with notice: %+v", stale)
	}
	mu.Lock()
	count = hits[aliceKey+" /v1/hot/search?q=limited"]
	mu.Unlock()
	if count != 1 {
		t.Fatalf("expected backoff to avoid a second upstream call, got %d", count)
	}
	expired.Store(true)
	status := bodyAs[struct{ Binding bindingResponse }](t,
		call(t, handler, "GET", "/api/v1/bingyan/me", "", alice.Token, 200))
	if status.Binding.Status != "expired" {
		t.Fatalf("upstream 401 should expire only the binding: %+v", status)
	}
	me := bodyAs[struct{ Binding bindingResponse }](t, call(t, handler, "GET", "/api/v1/me", "", alice.Token, 200))
	if me.Binding.Status != "expired" {
		t.Fatal("binding expiration did not persist")
	}
	call(t, handler, "DELETE", connect, "", alice.Token, 204)
	assertErrorCode(t, call(t, handler, "GET", rawDetail, "", alice.Token, 409), "BINGYAN_NOT_CONNECTED")
	call(t, handler, "GET", rawDetail, "", bob.Token, 200)
}

func TestUnbindPreventsInFlightRecache(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/me" {
			mockJSON(w, 200, `{"nickname":"快照测试"}`)
			return
		}
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		mockJSON(w, 200, `{"terms":[]}`)
	}))
	t.Cleanup(upstream.Close)
	db, handler := openBingyanServer(t, filepath.Join(t.TempDir(), "inflight.db"), upstream.URL)
	user := registerBingyanUser(t, handler, "解绑测试")
	call(t, handler, "POST", "/api/v1/bingyan/connect", `{"apiKey":"`+aliceKey+`"}`, user.Token, 200)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest("GET", "/api/v1/bingyan/schedule/terms", nil)
		req.Header.Set("Authorization", "Bearer "+user.Token)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		done <- res
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach upstream")
	}
	call(t, handler, "DELETE", "/api/v1/bingyan/connect", "", user.Token, 204)
	close(release)
	select {
	case response := <-done:
		if response.Code != 409 {
			t.Fatalf("old request returned after disconnect: %d %s", response.Code, response.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old request did not complete")
	}
	account, err := db.UserByKey(t.Context(), user.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := db.BingyanBinding(t.Context(), account.ID)
	if err != nil || binding.Status != "disconnected" {
		t.Fatal("an in-flight request recreated a deleted binding")
	}
}
