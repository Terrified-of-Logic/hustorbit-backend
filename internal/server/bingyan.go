package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
)

type bindingResponse struct {
	Status    string     `json:"status"`
	KeyMasked string     `json:"keyMasked"`
	UpdatedAt *time.Time `json:"updatedAt"`
}

func presentBinding(binding store.BingyanBinding) bindingResponse {
	item := bindingResponse{Status: binding.Status, KeyMasked: binding.KeyMasked}
	if !binding.UpdatedAt.IsZero() {
		when := binding.UpdatedAt.In(beijing)
		item.UpdatedAt = &when
	}
	return item
}

func (a *api) registerBingyanRoutes(account *gin.RouterGroup) {
	group := account.Group("/bingyan", a.requireBearer)
	group.POST("/connect", a.connectBingyan)
	group.DELETE("/connect", a.disconnectBingyan)
	for i, endpoint := range bingyan.Endpoints {
		group.GET(endpoint.LocalPath, a.proxyBingyan(bingyan.Route(i), endpoint.Param))
	}
}

func (a *api) connectBingyan(c *gin.Context) {
	var request struct {
		APIKey string `json:"apiKey"`
	}
	if !readJSON(c, &request) {
		return
	}
	if !bingyan.ValidKey(request.APIKey) {
		validationError(c, "apiKey", "请输入 8–200 位的冰岩 API Key")
		return
	}
	binding, err := a.bingyan.Connect(c.Request.Context(), currentUser(c).ID, request.APIKey)
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	c.JSON(http.StatusOK, presentBinding(binding))
}

func (a *api) disconnectBingyan(c *gin.Context) {
	if err := a.store.DeleteBingyanBinding(c.Request.Context(), currentUser(c).ID); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) proxyBingyan(route bingyan.Route, param string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		binding, err := a.store.BingyanBinding(ctx, currentUser(c).ID)
		if err != nil {
			a.fail(c, err)
			return
		}
		result, err := a.bingyan.Fetch(ctx, binding, route, c.Param(param), c.Request.URL.RawQuery)
		copyBingyanHeaders(c, result.Headers)
		var expired *bingyan.Expired
		switch {
		case errors.As(err, &expired):
			c.JSON(http.StatusOK, gin.H{"binding": presentBinding(expired.Binding)})
		case err != nil:
			a.bingyanError(c, err)
		default:
			if err := a.rememberRawCourses(ctx, binding, route, result.Body); err != nil {
				a.bingyanError(c, err)
				return
			}
			if result.Notice != nil {
				var payload map[string]json.RawMessage
				if err := json.Unmarshal(result.Body, &payload); err != nil || payload == nil {
					a.bingyanError(c, invalidBingyanResponse())
					return
				}
				payload["stale"] = json.RawMessage("true")
				payload["notice"], _ = json.Marshal(noticeOf(result.Notice))
				c.Header("X-Hustorbit-Stale", "true")
				if result.Notice.RetryAfter != nil {
					c.Header("Retry-After", strconv.Itoa(*result.Notice.RetryAfter))
				}
				c.JSON(http.StatusOK, payload)
				return
			}
			c.Data(http.StatusOK, "application/json; charset=utf-8", result.Body)
		}
	}
}

type bingyanNotice struct {
	Code              string `json:"code"`
	RetryAfterSeconds *int   `json:"retryAfterSeconds,omitempty"`
}

func noticeOf(issue *bingyan.Issue) *bingyanNotice {
	if issue == nil {
		return nil
	}
	return &bingyanNotice{Code: issue.Code, RetryAfterSeconds: issue.RetryAfter}
}

func invalidBingyanResponse() *bingyan.Issue {
	return &bingyan.Issue{Status: http.StatusServiceUnavailable, Code: "BINGYAN_UNAVAILABLE", Message: "冰岩返回的课程数据不可用"}
}

func copyBingyanHeaders(c *gin.Context, upstream http.Header) {
	for _, name := range []string{"Retry-After", "X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
		if value := upstream.Get(name); value != "" {
			c.Header(name, value)
		}
	}
}

func (a *api) bingyanError(c *gin.Context, err error) {
	var issue *bingyan.Issue
	var expired *bingyan.Expired
	switch {
	case errors.As(err, &issue):
		details := gin.H{}
		if issue.Upstream != nil {
			details["upstream"] = issue.Upstream
		}
		if issue.Scope != "" {
			details["requiredScope"] = issue.Scope
		}
		if issue.RetryAfter != nil {
			details["retryAfterSeconds"] = *issue.RetryAfter
			c.Header("Retry-After", strconv.Itoa(*issue.RetryAfter))
		}
		writeError(c, issue.Status, issue.Code, issue.Message, details)
	case errors.As(err, &expired):
		writeError(c, http.StatusConflict, "BINGYAN_NOT_CONNECTED", "冰岩连接已失效，请重新连接",
			gin.H{"binding": presentBinding(expired.Binding)})
	case errors.Is(err, store.ErrBingyanBindingChanged):
		respondError(c, http.StatusConflict, "CONFLICT", "冰岩连接已变更，请重试")
	default:
		a.fail(c, err)
	}
}
