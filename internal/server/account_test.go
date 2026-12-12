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

	"github.com/golang-jwt/jwt/v5"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

const testSecret = "hustorbit-contract-test-key-at-least-32-bytes"

func openContractServer(t *testing.T, path string) (*store.Store, http.Handler) {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(config.Config{Env: "production", JWTSecret: testSecret}, logger, db)
	if err != nil {
		t.Fatal(err)
	}
	return db, srv.Handler
}

func call(t *testing.T, handler http.Handler, method, path, body, token string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "https://hustorbit.test"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != wantStatus {
		t.Fatalf("%s %s status = %d, want %d, body = %s", method, path, res.Code, wantStatus, res.Body)
	}
	return res
}

func bodyAs[T any](t *testing.T, res *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func assertErrorCode(t *testing.T, res *httptest.ResponseRecorder, code string) {
	t.Helper()
	body := bodyAs[struct {
		Error struct {
			Code      string
			Message   string
			RequestID string
		}
	}](t, res)
	if body.Error.Code != code || body.Error.Message == "" || body.Error.RequestID == "" ||
		body.Error.RequestID != res.Header().Get("X-Request-ID") {
		t.Fatalf("unexpected error response: %s", res.Body)
	}
}

type testAuthResult struct {
	Token   string
	Account accountResponse
}

func TestAccountAndProfileContract(t *testing.T) {
	const registerPath = "/api/v1/auth/register"
	const loginPath = "/api/v1/auth/login"
	const mePath = "/api/v1/me"
	const profilePath = "/api/v1/profile"
	path := filepath.Join(t.TempDir(), "student records.db")
	db, handler := openContractServer(t, path)
	const aliceCredentials = `{"nickname":"张三","password":"abcdef"}`
	const bobCredentials = `{"nickname":"李四","password":"abcdef"}`

	assertErrorCode(t, call(t, handler, "GET", mePath, "", "", 401), "AUTH_REQUIRED")
	assertErrorCode(t, call(t, handler, "POST", registerPath, `{"nickname":"张","password":"abcdef"}`, "", 400), "VALIDATION_FAILED")
	registered := bodyAs[testAuthResult](t, call(t, handler, "POST", registerPath, aliceCredentials, "", 201))
	if registered.Token == "" || !strings.HasPrefix(registered.Account.ID, "acc_") || registered.Account.Nickname != "张三" ||
		!strings.HasSuffix(registered.Account.CreatedAt.Format(time.RFC3339), "+08:00") {
		t.Fatalf("invalid registration result: %+v", registered.Account)
	}
	assertErrorCode(t, call(t, handler, "POST", registerPath, aliceCredentials, "", 409), "NICKNAME_TAKEN")
	assertErrorCode(t, call(t, handler, "POST", loginPath, `{"nickname":"张三","password":"wrong password"}`, "", 401), "AUTH_INVALID_CREDENTIALS")
	alice := bodyAs[testAuthResult](t, call(t, handler, "POST", loginPath, aliceCredentials, "", 200))
	bob := bodyAs[testAuthResult](t, call(t, handler, "POST", registerPath, bobCredentials, "", 201))
	if alice.Account.ID != registered.Account.ID || alice.Account.ID == bob.Account.ID {
		t.Fatal("account IDs must be stable and distinct")
	}
	assertErrorCode(t, call(t, handler, "GET", mePath, "", "bad.token.invalid", 401), "AUTH_REQUIRED")
	expired := jwt.RegisteredClaims{
		Subject: alice.Account.ID, Issuer: tokenIssuer, ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expired).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	assertErrorCode(t, call(t, handler, "GET", mePath, "", token, 401), "AUTH_TOKEN_EXPIRED")

	me := bodyAs[map[string]json.RawMessage](t, call(t, handler, "GET", mePath, "", alice.Token, 200))
	if string(me["profile"]) != "null" || string(me["roles"]) != `["student"]` ||
		string(me["personalization"]) != "true" || len(me["binding"]) == 0 || len(me["consent"]) == 0 {
		t.Fatalf("new account response outside OpenAPI: %v", me)
	}
	const profile = `{"college":"计算机学院","major":"计算机科学与技术","enrollmentYear":2025,"targetCohort":2029,"interests":["算法"],"weeklyHours":0,"target":88.5,"teamPreference":"愿意组队","recommendationIntent":false}`
	assertErrorCode(t, call(t, handler, "PUT", profilePath, strings.Replace(profile, "88.5", "88.1", 1), alice.Token, 400), "VALIDATION_FAILED")
	saved := bodyAs[profileResponse](t, call(t, handler, "PUT", profilePath, profile, alice.Token, 200))
	if saved.College != "计算机学院" || saved.Grade != gradeAt(2025, time.Now()) || saved.WeeklyHours == nil || *saved.WeeklyHours != 0 ||
		saved.Meta["grade"].Source != "derived" || saved.Target == nil || *saved.Target != 88.5 ||
		saved.RecommendationIntent == nil || *saved.RecommendationIntent {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}
	me = bodyAs[map[string]json.RawMessage](t, call(t, handler, "GET", mePath+"?userId="+alice.Account.ID, "", bob.Token, 200))
	if string(me["profile"]) != "null" {
		t.Fatal("another account's profile was exposed")
	}

	crossSite := httptest.NewRequest(http.MethodPut, "https://hustorbit.test"+profilePath, strings.NewReader(profile))
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSite.Header.Set("Authorization", "Bearer "+alice.Token)
	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, crossSite)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("cross-site profile write status = %d", rejected.Code)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = openContractServer(t, path)
	loaded := bodyAs[struct{ Profile profileResponse }](t, call(t, handler, "GET", mePath, "", alice.Token, 200))
	if loaded.Profile.College != saved.College || loaded.Profile.TargetCohort != 2029 {
		t.Fatalf("profile unavailable after restart: %+v", loaded.Profile)
	}
	const replacement = `{"college":"计算机学院","major":"计算机科学与技术","enrollmentYear":2025,"grade":"大二","targetCohort":2029}`
	saved = bodyAs[profileResponse](t, call(t, handler, "PUT", profilePath, replacement, alice.Token, 200))
	if saved.WeeklyHours != nil || saved.Target != nil || saved.Interests == nil || len(saved.Interests) != 0 {
		t.Fatalf("optional fields were not cleared: %+v", saved)
	}
}
