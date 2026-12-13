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
	"time"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/store"
)

func TestChatStreamsBeforeCompletionAndRechecksConsent(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprintf("revoke=%t", revoke), func(t *testing.T) {
			resume := make(chan struct{})
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct{ Stream bool }
				if json.NewDecoder(r.Body).Decode(&input) != nil || !input.Stream {
					// Some builds generate a title separately after the turn succeeds.
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"小标题"}}]}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"private\",\"content\":\"第一段\"}}]}\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第二段\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(provider.Close)
			db, _ := openContractServer(t, filepath.Join(t.TempDir(), "stream.db"))
			srv, err := New(config.Config{Env: "production", JWTSecret: testSecret, AI: config.AIConfig{APIKey: "fixture", Endpoint: provider.URL}}, slog.New(slog.NewTextHandler(io.Discard, nil)), db)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(srv.Handler)
			t.Cleanup(server.Close)
			token := plannerToken(t, srv.Handler, "流式测试")
			call(t, srv.Handler, "PUT", aiConsentPath, `{"shareProfile":true,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":false}`, token, 200)
			req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+aiChatPath, strings.NewReader(`{"message":"你好","sessionId":"star","messageId":"m1"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", "application/x-ndjson")
			res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			decoder := json.NewDecoder(res.Body)
			type event struct {
				Type, Text, Code string
				Result           struct{ Answer, HistoryProof, MessageID string }
			}
			read := func() event {
				t.Helper()
				var e event
				if err := decoder.Decode(&e); err != nil {
					t.Fatal(err)
				}
				return e
			}
			if first := read(); first.Type != "delta" || first.Text != "第一段" || res.Header.Get("X-Accel-Buffering") != "no" {
				t.Fatalf("bad first event: %+v", first)
			}
			history := func() []store.AIChatTurn {
				return bodyAs[struct{ Items []store.AIChatTurn }](t, call(t, srv.Handler, "GET", "/api/v1/ai/sessions/star", "", token, 200)).Items
			}
			if len(history()) != 0 {
				t.Fatal("partial turn persisted")
			}
			if revoke {
				call(t, srv.Handler, "PUT", aiConsentPath, `{"shareProfile":false,"shareCourses":false,"shareGrades":false,"shareSchedule":false,"extractProfile":false}`, token, 200)
			}
			close(resume)
			if revoke {
				if e := read(); e.Type != "error" || e.Code != "AI_CONSENT_CHANGED" || len(history()) != 0 {
					t.Fatalf("revoked: %+v", e)
				}
				return
			}
			if e := read(); e.Type != "delta" || e.Text != "第二段" {
				t.Fatalf("bad delta: %+v", e)
			}
			done := read()
			if done.Type != "done" || done.Result.Answer != "第一段第二段" || done.Result.HistoryProof == "" || done.Result.MessageID != "m1" || len(history()) != 1 {
				t.Fatalf("bad final event: %+v", done)
			}
		})
	}
}
