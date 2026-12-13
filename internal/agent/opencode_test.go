package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

type testCompletionRequest struct {
	Messages   []message `json:"messages"`
	ToolChoice string    `json:"tool_choice"`
}

func testProvider(t *testing.T, serve func(http.ResponseWriter, testCompletionRequest)) *Service {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body testCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode completion request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		serve(w, body)
	}))
	t.Cleanup(provider.Close)
	service, err := New("fixture", provider.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func toolRequest(id string) toolCall {
	call := toolCall{ID: id, Type: "function"}
	call.Function.Name = "read_competition"
	call.Function.Arguments = "{}"
	return call
}

func writeCompletion(w http.ResponseWriter, reply message) {
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": reply}}})
}

func noRevocation(context.Context) error { return nil }

func TestRunHandlesParallelToolsAndReservesFinalAnswer(t *testing.T) {
	var calls, rounds atomic.Int32
	forceCount := 6
	service := testProvider(t, func(w http.ResponseWriter, req testCompletionRequest) {
		round := int(rounds.Add(1))
		switch round {
		case 1:
			batch := make([]toolCall, forceCount)
			for i := range batch {
				batch[i] = toolRequest("round-one-" + strconv.Itoa(i))
			}
			writeCompletion(w, message{Role: "assistant", ToolCalls: batch})
		case 2, 3:
			writeCompletion(w, message{Role: "assistant", ToolCalls: []toolCall{toolRequest("later-" + strconv.Itoa(round))}})
		case 4:
			if req.ToolChoice != "none" {
				t.Errorf("last round still allowed tools: %q", req.ToolChoice)
			}
			outputs := make(map[string]string)
			for _, m := range req.Messages {
				if m.Role == "tool" {
					outputs[m.CallID] = m.Content
				}
			}
			for i := range forceCount {
				key := "round-one-" + strconv.Itoa(i)
				if outputs[key] == "" {
					t.Errorf("missing response for %s", key)
				}
			}
			if len(outputs) != forceCount+2 {
				t.Errorf("tool response count = %d", len(outputs))
			}
			writeCompletion(w, message{Role: "assistant", Content: "已按已核验资料整理。"})
		default:
			t.Error("exceeded chat round limit")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	tool := Tool{Name: "read_competition", Parameters: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, _ string) (ToolResult, error) {
			index := calls.Add(1)
			return ToolResult{Data: index, Sources: []Source{{Title: "赛事公告", URL: fmt.Sprintf("https://example.edu/%d", index)}}}, nil
		}}
	answer, err := service.Run(t.Context(), "session", "system", "查比赛", []Exchange{{Question: "你好", Reply: "你好"}}, []Tool{tool}, noRevocation)
	if err != nil || calls.Load() != 8 || rounds.Load() != 4 || len(answer.Sources) != 8 || answer.Text == "" {
		t.Fatalf("unexpected run result: answer=%+v tool calls=%d rounds=%d err=%v", answer, calls.Load(), rounds.Load(), err)
	}
}

func TestRunRetriesTemporaryGatewayFailure(t *testing.T) {
	var calls atomic.Int32
	service := testProvider(t, func(w http.ResponseWriter, _ testCompletionRequest) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeCompletion(w, message{Role: "assistant", Content: "服务恢复"})
	})
	answer, err := service.Run(t.Context(), "session", "system", "你好", nil, nil, noRevocation)
	if err != nil || answer.Text != "服务恢复" || calls.Load() != 2 {
		t.Fatalf("temporary failure was not recovered: %+v, calls=%d, err=%v", answer, calls.Load(), err)
	}
}

func TestRunRechecksConsentBeforeRetry(t *testing.T) {
	var calls atomic.Int32
	service := testProvider(t, func(w http.ResponseWriter, _ testCompletionRequest) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	revoked := errors.New("consent revoked")
	answer, err := service.Run(t.Context(), "session", "system", "你好", nil, nil, func(context.Context) error {
		if calls.Load() > 0 {
			return revoked
		}
		return nil
	})
	if !errors.Is(err, revoked) || calls.Load() != 1 || answer.Text != "" {
		t.Fatalf("revoked request retried or returned an answer: %+v, calls=%d, err=%v", answer, calls.Load(), err)
	}
}
