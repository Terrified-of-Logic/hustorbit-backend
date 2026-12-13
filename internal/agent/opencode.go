// Package agent runs the model and its allowlisted tools on the server.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultModel    = "deepseek-v4.1-flash"
	defaultEndpoint = "https://opencode.ai/inference/go/openai/v1/chat/completions"
	Timeout         = 35 * time.Second
)

var (
	ErrBusy     = errors.New("agent is busy")
	ErrLimit    = errors.New("OpenCode Go rate limit reached")
	ErrRejected = errors.New("OpenCode Go rejected the request")
	ErrUpstream = errors.New("OpenCode Go request failed")
)

type upstreamError struct {
	stage     string
	status    int
	temporary bool
}

func (e *upstreamError) Error() string {
	if e.status != 0 {
		return fmt.Sprintf("%s: %s (HTTP %d)", ErrUpstream, e.stage, e.status)
	}
	return fmt.Sprintf("%s: %s", ErrUpstream, e.stage)
}

func (e *upstreamError) Unwrap() error { return ErrUpstream }

type Service struct {
	endpoint     string
	key          string
	model        string
	client       http.Client
	slots        chan struct{}
	profileSlots chan struct{}
}

// Model reports the model id sent to the provider.
func (s *Service) Model() string {
	if s == nil || s.model == "" {
		return DefaultModel
	}
	return s.model
}

func New(key, endpoint, model string) (*Service, error) {
	if key == "" {
		return nil, nil
	}
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	if model == "" {
		model = DefaultModel
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && net.ParseIP(parsed.Hostname()).IsLoopback())) {
		return nil, errors.New("AI endpoint must be an HTTPS URL or a loopback HTTP URL without credentials, query or fragment")
	}
	return &Service{endpoint: endpoint, key: key, model: model, slots: make(chan struct{}, 2), profileSlots: make(chan struct{}, 1), client: http.Client{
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
	return s.RunStream(ctx, session, system, prompt, history, tools, checkConsent, nil)
}

// RunStream checks consent again before each piece of model text leaves the service.
func (s *Service) RunStream(ctx context.Context, session, system, prompt string, history []Exchange, tools []Tool, checkConsent func(context.Context) error, emit TextDelta) (Answer, error) {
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
	const maxRounds, maxTools = 4, 24
	toolCalls := 0
	retryAvailable := true
	markupRetryAvailable := true
	for round := range maxRounds {
		// Reserve the last round for an answer, even if the model would keep searching.
		final := round == maxRounds-1 || toolCalls >= maxTools
		options := completionOptions{final: final}
		if emit != nil {
			options.emit = func(delta string) error {
				if err := checkConsent(ctx); err != nil {
					return err
				}
				return emit(delta)
			}
		}
		reply, err := s.completeChat(ctx, session, conversation, defs, options, checkConsent, &retryAvailable)
		if err != nil {
			return Answer{}, err
		}
		reply, valid := recoverToolMarkup(reply)
		if !valid && !final && markupRetryAvailable {
			markupRetryAvailable = false
			corrected := append([]message(nil), conversation...)
			corrected[0].Content += " 上一条回复的工具调用格式无效。需要工具时使用 API 的结构化调用，最终回复只写给用户看的内容。"
			reply, err = s.completeChat(ctx, session, corrected, defs, options, checkConsent, &retryAvailable)
			if err != nil {
				return Answer{}, err
			}
			reply, valid = recoverToolMarkup(reply)
		}
		if !valid {
			return Answer{}, &upstreamError{stage: "invalid tool markup"}
		}
		if len(reply.ToolCalls) == 0 || final {
			text := reply.Content
			if len(reply.ToolCalls) != 0 || strings.TrimSpace(text) == "" {
				if !final || toolCalls == 0 {
					return Answer{}, &upstreamError{stage: "empty chat answer"}
				}
				// Keep collected sources if upstream did not produce the final answer.
				text = "这次查询范围较大，已核对部分资料。请指定想进一步查看的赛事或届别。"
			}
			if err := checkConsent(ctx); err != nil {
				return Answer{}, err
			}
			return Answer{Text: text, Sources: sources}, nil
		}

		conversation = append(conversation, reply)
		for _, call := range reply.ToolCalls {
			if call.ID == "" || call.Type != "function" {
				return Answer{}, &upstreamError{stage: "invalid tool call"}
			}
			result := ToolResult{Status: "tool_unavailable"}
			tool, known := byName[call.Function.Name]
			switch {
			case toolCalls >= maxTools:
				result.Status = "tool_limit_reached"
			case known:
				if err := checkConsent(ctx); err != nil {
					return Answer{}, err
				}
				toolCalls++
				result, err = tool.Run(ctx, call.Function.Arguments)
				if err != nil {
					result = ToolResult{Status: "data_unavailable"}
				}
			}
			payload, err := json.Marshal(result)
			if err != nil || len(payload) > 32<<10 {
				conversation = append(conversation, message{Role: "tool", CallID: call.ID, Content: `{"status":"data_unavailable"}`})
				continue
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
	return Answer{}, &upstreamError{stage: "chat round limit"}
}

type completionOptions struct {
	emit     TextDelta
	jsonMode bool
	final    bool
}

func (s *Service) completeChat(ctx context.Context, session string, messages []message, tools []toolDefinition,
	options completionOptions, checkConsent func(context.Context) error, retryAvailable *bool,
) (message, error) {
	if err := checkConsent(ctx); err != nil {
		return message{}, err
	}
	reply, err := s.complete(ctx, session, messages, tools, options)
	var upstream *upstreamError
	if !*retryAvailable || !errors.As(err, &upstream) || !upstream.temporary {
		return reply, err
	}
	*retryAvailable = false
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return message{}, ctx.Err()
	case <-timer.C:
	}
	if err := checkConsent(ctx); err != nil {
		return message{}, err
	}
	return s.complete(ctx, session, messages, tools, options)
}

func (s *Service) complete(ctx context.Context, session string, messages []message, tools []toolDefinition, options completionOptions) (message, error) {
	var format json.RawMessage
	if options.jsonMode {
		format = json.RawMessage(`{"type":"json_object"}`)
	}
	var toolChoice string
	if options.final && len(tools) != 0 {
		toolChoice = "none"
	}
	body, err := json.Marshal(struct {
		Model          string           `json:"model"`
		Messages       []message        `json:"messages"`
		Tools          []toolDefinition `json:"tools,omitempty"`
		ToolChoice     string           `json:"tool_choice,omitempty"`
		MaxTokens      int              `json:"max_tokens"`
		Thinking       json.RawMessage  `json:"thinking"`
		Stream         bool             `json:"stream,omitempty"`
		ResponseFormat json.RawMessage  `json:"response_format,omitempty"`
	}{s.Model(), messages, tools, toolChoice, 1500, json.RawMessage(`{"type":"disabled"}`), options.emit != nil, format})
	if err != nil {
		return message{}, &upstreamError{stage: "encode request"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return message{}, &upstreamError{stage: "build request"}
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "hustorbit-agent/1.0")
	req.Header.Set("X-OpenCode-Session", session)
	if options.emit != nil {
		req.Header.Set("Accept", "text/event-stream")
	}
	res, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return message{}, ctx.Err()
		}
		return message{}, &upstreamError{stage: "transport", temporary: true}
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusTooManyRequests:
		return message{}, ErrLimit
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
		return message{}, ErrRejected
	case http.StatusOK:
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return message{}, &upstreamError{stage: "gateway response", status: res.StatusCode, temporary: true}
	default:
		return message{}, &upstreamError{stage: "unexpected status", status: res.StatusCode}
	}
	if options.emit != nil && strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		reply, err := readCompletionStream(res.Body, options.emit)
		if ctx.Err() != nil {
			return message{}, ctx.Err()
		}
		return reply, err
	}
	const maxBody = 128 << 10
	payload, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if ctx.Err() != nil {
		return message{}, ctx.Err()
	}
	if err != nil {
		return message{}, &upstreamError{stage: "read response", temporary: true}
	}
	if len(payload) > maxBody {
		return message{}, &upstreamError{stage: "response too large"}
	}
	var response struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &response) != nil || len(response.Choices) != 1 || response.Choices[0].Message.Role != "assistant" {
		return message{}, &upstreamError{stage: "invalid response shape"}
	}
	return response.Choices[0].Message, nil
}
