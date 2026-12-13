package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// A non-empty delta appends visible text. An empty one discards a provisional
// preamble when the assistant switches to a tool call.
type TextDelta func(string) error

type completionChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Finish string `json:"finish_reason"`
		Delta  struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			Reasoning string `json:"reasoning_content"`
			Calls     []struct {
				Index int `json:"index"`
				toolCall
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

// Keep possible DSML delimiters private even when split across SSE events.
// Once a delimiter appears, leave the rest to recoverToolMarkup.
func visiblePrefix(s string) (int, bool) {
	if toolMarkupStart.MatchString(s) {
		return 0, true
	}
	if i := strings.LastIndexByte(s, '<'); i >= 0 {
		for _, marker := range []string{"<|DSML", "<｜DSML", "</|DSML", "</｜DSML"} {
			if strings.HasPrefix(marker, s[i:]) {
				if i > 0 && s[i-1] == '\\' {
					i--
				}
				return i, false
			}
		}
	}
	return len(strings.TrimSuffix(s, "\\")), false
}

func readCompletionStream(body io.Reader, emit TextDelta) (message, error) {
	// SSE framing adds considerably more overhead than a single JSON response.
	scanner := bufio.NewScanner(io.LimitReader(body, 4<<20))
	scanner.Buffer(nil, 256<<10)
	reply := message{Role: "assistant"}
	var content, reasoning strings.Builder
	var pending string
	var visible, hidden, finished bool
	invalid := &upstreamError{stage: "invalid or incomplete completion stream"}
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(line[5:])
		if bytes.Equal(data, []byte("[DONE]")) {
			finished = true
			break
		}
		var chunk completionChunk
		if json.Unmarshal(data, &chunk) != nil || (chunk.Error != nil && string(chunk.Error) != "null") || chunk.Choices == nil {
			return message{}, invalid
		}
		if len(chunk.Choices) == 0 {
			continue // Usage-only event.
		}
		if len(chunk.Choices) != 1 || finished {
			return message{}, invalid
		}
		choice := chunk.Choices[0]
		d := choice.Delta
		if d.Role != "" && d.Role != "assistant" {
			return message{}, invalid
		}
		switch choice.Finish {
		case "":
		case "stop", "tool_calls", "length":
			finished = true
		default:
			return message{}, invalid
		}
		content.WriteString(d.Content)
		reasoning.WriteString(d.Reasoning)
		for _, part := range d.Calls {
			if part.Index < 0 || part.Index > len(reply.ToolCalls) || part.Index >= 64 {
				return message{}, invalid
			}
			if part.Index == len(reply.ToolCalls) {
				reply.ToolCalls = append(reply.ToolCalls, toolCall{})
			}
			call := &reply.ToolCalls[part.Index]
			if part.ID != "" {
				call.ID = part.ID
			}
			if part.Type != "" {
				call.Type = part.Type
			}
			call.Function.Name += part.Function.Name
			call.Function.Arguments += part.Function.Arguments
		}
		if hidden {
			continue
		}
		pending += d.Content
		n, markup := visiblePrefix(pending)
		if len(d.Calls) > 0 || markup {
			hidden = true
			if visible {
				if err := emit(""); err != nil {
					return message{}, err
				}
			}
		} else if n > 0 {
			if err := emit(pending[:n]); err != nil {
				return message{}, err
			}
			visible = true
			pending = pending[n:]
		}
	}
	if scanner.Err() != nil || !finished {
		return message{}, invalid
	}
	reply.Content, reply.Reasoning = content.String(), reasoning.String()
	return reply, nil
}
