package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
)

func requestLogger(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		requestID := "req_" + rand.Text()
		c.Header("X-Request-ID", requestID)
		c.Next()
		logger.Info("request", "method", c.Request.Method, "route", c.FullPath(),
			"status", c.Writer.Status(), "duration", time.Since(start), "request_id", requestID)
	}
}

func privateResponse(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Next()
}

func (a *api) recover(c *gin.Context, _ any) {
	a.logger.Error("panic recovered", "route", c.FullPath(), "stack", string(debug.Stack()))
	if c.Writer.Written() {
		c.Abort()
		return
	}
	respondError(c, http.StatusInternalServerError, "INTERNAL", "服务暂不可用")
}

func (a *api) fail(c *gin.Context, err error) {
	a.logger.Error("request failed", "route", c.FullPath(), "error", err)
	respondError(c, http.StatusInternalServerError, "INTERNAL", "服务暂不可用")
}

func respondError(c *gin.Context, status int, code, message string) {
	writeError(c, status, code, message, nil)
}

func validationError(c *gin.Context, field, message string) {
	writeError(c, http.StatusBadRequest, "VALIDATION_FAILED", "请求参数不合法", gin.H{"fields": gin.H{field: message}})
}

func writeError(c *gin.Context, status int, code, message string, details gin.H) {
	payload := gin.H{"code": code, "message": message, "requestId": c.Writer.Header().Get("X-Request-ID")}
	if details != nil {
		payload["details"] = details
	}
	c.AbortWithStatusJSON(status, gin.H{"error": payload})
}

func readJSON[T any](c *gin.Context, dst *T) bool {
	return readJSONLimit(c, dst, 16<<10)
}

func readJSONLimit[T any](c *gin.Context, dst *T, limit int64) bool {
	if c.ContentType() != "application/json" {
		validationError(c, "body", "请求须使用 application/json")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	var object *T
	err := decoder.Decode(&object)
	if err == nil && object != nil {
		var extra any
		err = decoder.Decode(&extra)
		if err == io.EOF {
			*dst = *object
			return true
		}
	}
	var limitError *http.MaxBytesError
	if errors.As(err, &limitError) {
		validationError(c, "body", "请求体超过大小限制")
		return false
	}
	validationError(c, "body", "请提交一个符合契约的 JSON 对象")
	return false
}
