package bingyan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultOrigin = "https://open-api.bingyan.net"
const maxBodySize = 8 << 20

type UpstreamError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Scope   string `json:"scope,omitempty"`
}

type Issue struct {
	Status     int
	Code       string
	Message    string
	Scope      string
	RetryAfter *int
	Upstream   *UpstreamError
}

func (i *Issue) Error() string { return i.Code }

func unavailable() *Issue {
	return &Issue{Status: http.StatusServiceUnavailable, Code: "BINGYAN_UNAVAILABLE", Message: "冰岩开放平台暂不可用"}
}

func NotConnected() *Issue {
	return &Issue{Status: http.StatusConflict, Code: "BINGYAN_NOT_CONNECTED", Message: "请先连接冰岩开放平台"}
}

func invalidKey() *Issue {
	return &Issue{Status: http.StatusBadRequest, Code: "BINGYAN_KEY_INVALID", Message: "冰岩 API Key 无效或已撤销"}
}

func rateLimited() *Issue {
	return &Issue{Status: http.StatusTooManyRequests, Code: "BINGYAN_RATE_LIMITED", Message: "冰岩开放平台调用过于频繁"}
}

type client struct {
	origin *url.URL
	http   *http.Client
}

func newClient(origin string) (*client, error) {
	if origin == "" {
		origin = defaultOrigin
	}
	target, err := url.Parse(origin)
	if err != nil {
		return nil, errors.New("BINGYAN_BASE_URL must be an HTTPS origin")
	}
	host := target.Hostname()
	ip := net.ParseIP(host)
	loopback := (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost")
	path := strings.TrimRight(target.Path, "/")
	if host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" ||
		(target.Scheme != "https" && !(target.Scheme == "http" && loopback)) ||
		(path != "" && path != "/v1") {
		return nil, errors.New("BINGYAN_BASE_URL must be an HTTPS origin (HTTP is allowed on loopback)")
	}
	target.Path, target.RawPath = "", ""
	return &client{
		origin: target,
		http: &http.Client{
			Timeout:       3 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *client) get(ctx context.Context, apiKey string, endpoint Endpoint, id, query string) ([]byte, http.Header, *Issue) {
	target := *c.origin
	target.Path = endpoint.UpstreamPath
	if id != "" {
		target.Path += "/" + id
	}
	target.RawQuery = query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, nil, unavailable()
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, unavailable()
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil || len(payload) > maxBodySize {
		return nil, resp.Header, unavailable()
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.Header, upstreamIssue(resp.StatusCode, resp.Header, payload, endpoint.Scope, apiKey)
	}
	if raw := bytes.TrimSpace(payload); len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return nil, resp.Header, unavailable()
	}
	return payload, resp.Header, nil
}

func upstreamIssue(status int, headers http.Header, payload []byte, scope, key string) *Issue {
	var body struct {
		Error *UpstreamError `json:"error"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.Error != nil {
		body.Error.Code = strings.ReplaceAll(body.Error.Code, key, "[redacted]")
		body.Error.Message = strings.ReplaceAll(body.Error.Message, key, "[redacted]")
		body.Error.Scope = strings.ReplaceAll(body.Error.Scope, key, "[redacted]")
	}
	var issue *Issue
	switch status {
	case http.StatusUnauthorized:
		issue = invalidKey()
	case http.StatusForbidden:
		issue = &Issue{Status: status, Code: "FORBIDDEN", Message: "冰岩开放平台拒绝访问"}
		if body.Error != nil && (body.Error.Scope != "" || strings.Contains(body.Error.Code, "scope")) {
			issue.Code, issue.Message, issue.Scope = "BINGYAN_SCOPE_MISSING", "冰岩 API Key 缺少权限", scope
			if body.Error.Scope != "" {
				issue.Scope = body.Error.Scope
			}
		}
	case http.StatusBadRequest:
		issue = &Issue{Status: status, Code: "VALIDATION_FAILED", Message: "冰岩请求参数不合法"}
	case http.StatusNotFound:
		issue = &Issue{Status: status, Code: "NOT_FOUND", Message: "冰岩资源不存在"}
	case http.StatusTooManyRequests:
		issue = rateLimited()
	default:
		issue = unavailable()
	}
	issue.Upstream = body.Error
	issue.RetryAfter = retryAfter(headers.Get("Retry-After"))
	return issue
}

func retryAfter(value string) *int {
	if value == "" {
		return nil
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return &seconds
	}
	if at, err := http.ParseTime(value); err == nil {
		seconds := max(0, int((time.Until(at)+time.Second-1)/time.Second))
		return &seconds
	}
	return nil
}
