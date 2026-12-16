package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func requireAdmin(c *gin.Context) {
	if currentUser(c).Role != "admin" {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "需要管理员权限")
		return
	}
	c.Next()
}

func (a *api) adminOverview(c *gin.Context) {
	result, err := a.store.AdminOverview(c.Request.Context(), time.Now())
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func isAccountRole(role string) bool {
	return role == "student" || role == "operator" || role == "admin"
}

func (a *api) adminUsers(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 1_000_000 {
		validationError(c, "page", "页码不合法")
		return
	}
	size, err := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if err != nil || size < 1 || size > 100 {
		validationError(c, "pageSize", "每页可查看 1–100 个账号")
		return
	}
	filter := store.UserFilter{Search: strings.TrimSpace(c.Query("q")), Role: c.Query("role"), Offset: (page - 1) * size, Limit: size}
	if utf8.RuneCountInString(filter.Search) > 100 {
		validationError(c, "q", "关键词最多 100 个字符")
		return
	}
	if filter.Role != "" && !isAccountRole(filter.Role) {
		validationError(c, "role", "请选择有效的角色")
		return
	}
	switch status := c.Query("status"); status {
	case "":
	case "active", "disabled":
		disabled := status == "disabled"
		filter.Disabled = &disabled
	default:
		validationError(c, "status", "请选择有效的账号状态")
		return
	}
	users, total, err := a.store.AdminUsers(c.Request.Context(), filter)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": users, "total": total, "page": page, "pageSize": size})
}

func (a *api) adminManageUser(c *gin.Context) {
	var in struct {
		Version  *int64  `json:"version"`
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if !readJSON(c, &in) {
		return
	}
	if in.Version == nil || *in.Version < 0 {
		validationError(c, "version", "请提供账号版本")
		return
	}
	if (in.Role == nil) == (in.Disabled == nil) {
		validationError(c, "body", "请单独修改角色或启用状态")
		return
	}
	var role string
	if in.Role != nil {
		role = *in.Role
		if !isAccountRole(role) {
			validationError(c, "role", "请选择有效的角色")
			return
		}
	}
	err := a.store.ManageUser(c.Request.Context(), currentUser(c), c.Param("id"), *in.Version, role, in.Disabled)
	switch {
	case errors.Is(err, store.ErrAccessForbidden):
		respondError(c, 403, "FORBIDDEN", "不能修改自身账号或当前权限不足")
	case errors.Is(err, store.ErrAccessConflict):
		respondError(c, 409, "CONFLICT", "账号状态已变更，请刷新后重试")
	case !a.academicError(c, err, "用户不存在"):
		c.Status(http.StatusNoContent)
	}
}
