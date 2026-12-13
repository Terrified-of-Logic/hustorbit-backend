package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestStreamAssemblesToolCallsAndResetsPreamble(t *testing.T) {
	service := testProvider(t, func(w http.ResponseWriter, req testCompletionRequest) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if req.Messages[len(req.Messages)-1].Role == "user" {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"role":"assistant","reasoning_content":"private","content":"先查一下"}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"read_","arguments":"{"}},{"index":1,"id":"b","type":"function","function":{"name":"read_competition","arguments":"{}"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"competition","arguments":"}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
			return
		}
		if len(req.Messages) != 5 || req.Messages[2].Reasoning != "private" || req.Messages[3].CallID != "a" || req.Messages[4].CallID != "b" {
			t.Errorf("tool history: %+v", req.Messages)
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"查到"}}]}

data: {"choices":[{"delta":{"content":"了"},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{}}

data: [DONE]

`)
	})
	var deltas []string
	var calls int
	tool := Tool{Name: "read_competition", Run: func(_ context.Context, args string) (ToolResult, error) {
		calls++
		if args != "{}" {
			t.Errorf("arguments: %q", args)
		}
		return ToolResult{Sources: []Source{{URL: "https://example.org"}}}, nil
	}}
	result, err := service.RunStream(t.Context(), "id", "system", "question", nil, []Tool{tool}, noRevocation, func(text string) error {
		deltas = append(deltas, text)
		return nil
	})
	if err != nil || calls != 2 || result.Text != "查到了" || len(result.Sources) != 1 || strings.Join(deltas, "/") != "先查一下//查到/了" {
		t.Fatalf("result=%+v calls=%d deltas=%q err=%v", result, calls, deltas, err)
	}
}

func TestStreamHidesSplitToolMarkup(t *testing.T) {
	for _, tag := range []string{"<｜DSML｜calls>", `\</|DSML|calls>`} {
		var body strings.Builder
		for _, r := range "1 < 2" + tag + "private" {
			fmt.Fprintf(&body, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\r\n\r\n", string(r))
		}
		body.WriteString("data: [DONE]\n\n")
		var visible string
		reply, err := readCompletionStream(strings.NewReader(body.String()), func(delta string) error {
			visible += delta
			return nil
		})
		if err != nil || visible != "1 < 2" || !strings.Contains(reply.Content, "private") {
			t.Fatalf("visible=%q reply=%+v err=%v", visible, reply, err)
		}
	}
}

func TestStreamRequiresCompletion(t *testing.T) {
	for _, tail := range []string{"", "data: {bad}\n", "data: {\"error\":{}}\n\n", "data: {\"choices\":[{\"finish_reason\":\"error\"}]}\n\n"} {
		_, err := readCompletionStream(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"一部分\"}}]}\n\n"+tail), func(string) error { return nil })
		if !errors.Is(err, ErrUpstream) {
			t.Fatalf("accepted incomplete stream with tail %q", tail)
		}
	}
}
