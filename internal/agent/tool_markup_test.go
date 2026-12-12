package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRunRecoversToolMarkup(t *testing.T) {
	const block = `我先查原始公告。
<｜DSML｜ calls>
<｜DSML｜ invoke name="get_competition"><｜DSML｜ parameter name="id" string="true">lanqiao-cup-2027</｜DSML｜ parameter></｜DSML｜ invoke>
<｜DSML｜ invoke name="get_competition"><｜DSML｜ parameter name="id" string="true">ccpc-2026</｜DSML｜ parameter></｜DSML｜ invoke>
<｜DSML｜ invoke name="unknown_tool"></｜DSML｜ invoke>
</｜DSML｜ calls>`
	round := 0
	service := testProvider(t, func(w http.ResponseWriter, req testCompletionRequest) {
		round++
		if round == 1 {
			writeCompletion(w, message{Role: "assistant", Content: block})
			return
		}
		tools := 0
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "DSML") {
				t.Errorf("tool markup was replayed: %s", m.Content)
			}
			if m.Role == "tool" {
				tools++
			}
		}
		if tools != 3 {
			t.Errorf("tool outputs = %d, want 3", tools)
		}
		writeCompletion(w, message{Role: "assistant", Content: "已查到两项赛事。"})
	})
	var ids []string
	tool := Tool{Name: "get_competition", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(_ context.Context, args string) (ToolResult, error) {
		var params struct{ ID string }
		if err := json.Unmarshal([]byte(args), &params); err != nil {
			return ToolResult{}, err
		}
		ids = append(ids, params.ID)
		return ToolResult{Status: "ok"}, nil
	}}
	answer, err := service.Run(t.Context(), "session", "system", "查两项赛事", nil, []Tool{tool}, noRevocation)
	if err != nil || answer.Text != "已查到两项赛事。" || strings.Join(ids, ",") != "lanqiao-cup-2027,ccpc-2026" {
		t.Fatalf("unexpected recovery: %+v, tools=%v, err=%v", answer, ids, err)
	}
	if got := CleanToolMarkup(block); got != "我先查原始公告。" {
		t.Fatalf("historical reply still has markup: %q", got)
	}
	if got := CleanToolMarkup("已核对。\n<｜DSML｜ calls>"); got != "已核对。" {
		t.Fatalf("truncated markup still visible: %q", got)
	}
}
