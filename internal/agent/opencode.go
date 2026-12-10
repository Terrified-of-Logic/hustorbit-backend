// Package agent runs the model and its allowlisted tools on the server.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	Model           = "deepseek-v4.1-flash"
	defaultEndpoint = "https://opencode.ai/inference/go/openai/v1/chat/completions"
	Timeout         = 35 * time.Second
)

var (
	ErrBusy     = errors.New("agent is busy")
	ErrLimit    = errors.New("OpenCode Go rate limit reached")
	ErrRejected = errors.New("OpenCode Go rejected the request")
	ErrUpstream = errors.New("OpenCode Go request failed")
)

type Service struct {
	endpoint string
	key      string
	client   http.Client
	slots    chan struct{}
}

func New(key, endpoint string) (*Service, error) {
	if key == "" {
		return nil, nil
	}
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && net.ParseIP(parsed.Hostname()).IsLoopback())) {
		return nil, errors.New("AI endpoint must be an HTTPS URL or a loopback HTTP URL without credentials, query or fragment")
	}
	return &Service{endpoint: endpoint, key: key, slots: make(chan struct{}, 2), client: http.Client{
		Timeout: Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

type Source struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type ToolResult struct {
	Data    any      `json:"data,omitempty"`
	Sources []Source `json:"sources,omitempty"`
	Status  string   `json:"status,omitempty"`
}

type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Run         func(context.Context, string) (ToolResult, error)
}

type toolDefinition struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type message struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	Reasoning string     `json:"reasoning_content,omitempty"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
	CallID    string     `json:"tool_call_id,omitempty"`
}

type Exchange struct {
	Question string
	Reply    string
}

type Answer struct {
	Text    string   `json:"answer"`
	Sources []Source `json:"sources"`
}

// Run checks consent before sending each model request and returning an answer.
func (s *Service) Run(ctx context.Context, session, system, prompt string, history []Exchange, tools []Tool, checkConsent func(context.Context) error) (Answer, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return Answer{}, ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	defs := make([]toolDefinition, 0, len(tools))
	byName := make(map[string]Tool, len(tools))
	for _, tool := range tools {
		def := toolDefinition{Type: "function"}
		def.Function.Name, def.Function.Description, def.Function.Parameters = tool.Name, tool.Description, tool.Parameters
		defs = append(defs, def)
		byName[tool.Name] = tool
	}
	conversation := []message{{Role: "system", Content: system}}
	for _, turn := range history {
		conversation = append(conversation, message{Role: "user", Content: turn.Question}, message{Role: "assistant", Content: turn.Reply})
	}
	conversation = append(conversation, message{Role: "user", Content: prompt})
	sources := []Source{}
	seen := make(map[string]bool)
	const maxRequests = 4
	for round := range maxRequests {
		if err := checkConsent(ctx); err != nil {
			return Answer{}, err
		}
		reply, err := s.complete(ctx, session, conversation, defs, false)
		if err != nil {
			return Answer{}, err
		}
		if len(reply.ToolCalls) == 0 {
			if strings.TrimSpace(reply.Content) == "" {
				return Answer{}, ErrUpstream
			}
			if err := checkConsent(ctx); err != nil {
				return Answer{}, err
			}
			return Answer{Text: reply.Content, Sources: sources}, nil
		}
		if round == maxRequests-1 || len(reply.ToolCalls) > 4 {
			return Answer{}, ErrUpstream
		}
		conversation = append(conversation, reply)
		for _, call := range reply.ToolCalls {
			if call.ID == "" || call.Type != "function" {
				return Answer{}, ErrUpstream
			}
			result := ToolResult{Status: "tool_unavailable"}
			if tool, ok := byName[call.Function.Name]; ok {
				if err := checkConsent(ctx); err != nil {
					return Answer{}, err
				}
				result, err = tool.Run(ctx, call.Function.Arguments)
				if err != nil {
					result = ToolResult{Status: "data_unavailable"}
				}
			}
			payload, err := json.Marshal(result)
			if err != nil || len(payload) > 32<<10 {
				return Answer{}, ErrUpstream
			}
			conversation = append(conversation, message{Role: "tool", CallID: call.ID, Content: string(payload)})
			for _, source := range result.Sources {
				if !seen[source.URL] {
					seen[source.URL] = true
					sources = append(sources, source)
				}
			}
		}
	}
	return Answer{}, ErrUpstream
}

func (s *Service) complete(ctx context.Context, session string, messages []message, tools []toolDefinition, jsonMode bool) (message, error) {
	var format json.RawMessage
	if jsonMode {
		format = json.RawMessage(`{"type":"json_object"}`)
	}
	body, err := json.Marshal(struct {
		Model          string           `json:"model"`
		Messages       []message        `json:"messages"`
		Tools          []toolDefinition `json:"tools,omitempty"`
		MaxTokens      int              `json:"max_tokens"`
		Thinking       json.RawMessage  `json:"thinking"`
		ResponseFormat json.RawMessage  `json:"response_format,omitempty"`
	}{Model, messages, tools, 1500, json.RawMessage(`{"type":"disabled"}`), format})
	if err != nil {
		return message{}, ErrUpstream
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return message{}, ErrUpstream
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "hustorbit-agent/1.0")
	req.Header.Set("X-OpenCode-Session", session)
	res, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return message{}, ctx.Err()
		}
		return message{}, ErrUpstream
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusTooManyRequests:
		return message{}, ErrLimit
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
		return message{}, ErrRejected
	case http.StatusOK:
	default:
		return message{}, ErrUpstream
	}
	const maxBody = 128 << 10
	payload, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if ctx.Err() != nil {
		return message{}, ctx.Err()
	}
	if err != nil || len(payload) > maxBody {
		return message{}, ErrUpstream
	}
	var response struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &response) != nil || len(response.Choices) != 1 || response.Choices[0].Message.Role != "assistant" {
		return message{}, ErrUpstream
	}
	return response.Choices[0].Message, nil
}
