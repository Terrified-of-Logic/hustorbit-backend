package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

var catalogKinds = []string{"competitions", "curricula", "policies"}

func (a *api) registerAdminRoutes(account *gin.RouterGroup) {
	admin := account.Group("/admin", a.requireBearer, requireOperator)
	admin.GET("/overview", a.adminOverview)
	admin.GET("/users", requireAdmin, a.adminUsers)
	admin.PATCH("/users/:id", requireAdmin, a.adminManageUser)
	admin.GET("/leads", a.adminLeads)
	admin.PUT("/leads/:id", a.adminReviewLead)
	admin.GET("/audit", a.adminAudit)
	admin.GET("/:kind", a.adminCatalog)
	admin.GET("/:kind/:id", a.adminCatalogItem)
	admin.POST("/:kind", a.adminSaveDraft)
	admin.PATCH("/:kind/:id", a.adminSaveDraft)
	admin.POST("/:kind/:id/:action", a.adminTransition)
	admin.POST("/updates", a.adminUpdate)
}

func requireOperator(c *gin.Context) {
	role := currentUser(c).Role
	if role != "operator" && role != "admin" {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "需要运营权限")
		return
	}
	c.Next()
}

func (a *api) adminCatalog(c *gin.Context) {
	kind := c.Param("kind")
	if !slices.Contains(catalogKinds, kind) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "内容类型不存在")
		return
	}
	items, drafts, err := a.store.CatalogItems(c.Request.Context(), kind)
	if err != nil {
		a.fail(c, err)
		return
	}
	// Keep list responses bounded by sending full JSON only on the detail route.
	summary := func(item store.CatalogItem) gin.H {
		var labels struct {
			Name       string `json:"name"`
			Edition    string `json:"edition"`
			Level      string `json:"level"`
			VerifiedOn string `json:"verified_on"`
			Major      string `json:"major"`
			College    string `json:"college"`
		}
		_ = json.Unmarshal(item.Payload, &labels)
		text := strings.Trim(strings.Join([]string{labels.Name, labels.College, labels.Major}, " "), " ")
		if text == "" {
			text = item.ID
		}
		row := gin.H{"id": item.ID, "status": item.Status, "title": text}
		if kind == "competitions" {
			row["edition"] = labels.Edition
			row["level"] = labels.Level
			row["verifiedOn"] = labels.VerifiedOn
		}
		return row
	}
	live, reviews := []gin.H{}, []gin.H{}
	for _, item := range items {
		live = append(live, summary(item))
	}
	for _, item := range drafts {
		row := summary(item.CatalogItem)
		row["version"] = item.Version
		reviews = append(reviews, row)
	}
	c.JSON(http.StatusOK, gin.H{"items": live, "drafts": reviews})
}

func (a *api) adminCatalogItem(c *gin.Context) {
	kind, id := c.Param("kind"), c.Param("id")
	if !slices.Contains(catalogKinds, kind) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "内容类型不存在")
		return
	}
	live, draft, err := a.store.CatalogItem(c.Request.Context(), kind, id)
	if a.academicError(c, err, "内容不存在") {
		return
	}
	history, err := a.store.CatalogAudit(c.Request.Context(), kind, id, 15, false, false)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"live": live, "draft": draft, "history": history})
}

func (a *api) adminSaveDraft(c *gin.Context) {
	kind := c.Param("kind")
	if !slices.Contains(catalogKinds, kind) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "内容类型不存在")
		return
	}
	var input struct {
		Payload json.RawMessage `json:"payload"`
		Version int64           `json:"version"`
	}
	if !readJSONLimit(c, &input, 2<<20) {
		return
	}
	id, raw, err := validatedCatalogPayload(kind, input.Payload)
	if err != nil {
		validationError(c, "payload", err.Error())
		return
	}
	if pathID := c.Param("id"); pathID != "" && pathID != id {
		validationError(c, "payload", "内容 ID 与路径不一致")
		return
	}
	item, err := a.store.SaveCatalogDraft(c.Request.Context(), currentUser(c).Username, kind, id, raw, input.Version)
	if !a.adminError(c, err) {
		c.JSON(http.StatusOK, item)
	}
}

func validatedCatalogPayload(kind string, raw json.RawMessage) (string, json.RawMessage, error) {
	decode := func(item any) error {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return errors.New("请提供内容 JSON 对象")
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(item); err != nil {
			return err
		}
		if d.Decode(new(any)) != io.EOF {
			return errors.New("只接受一个 JSON 对象")
		}
		return nil
	}
	var id string
	var value any
	switch kind {
	case "competitions":
		var row competition.Edition
		if err := decode(&row); err != nil {
			return "", nil, err
		}
		if row.PublicationStatus != "cancelled" {
			row.PublicationStatus = "published"
		}
		if err := row.Validate(); err != nil {
			return "", nil, err
		}
		id, value = row.ID, row
	case "curricula":
		var row academic.Curriculum
		if err := decode(&row); err != nil {
			return "", nil, err
		}
		version := 1
		if row.DurationYears != 0 {
			version = 2
		}
		row.Status = "published"
		if err := (academic.Bundle{SchemaVersion: version, Curricula: []academic.Curriculum{row}}).Validate(); err != nil {
			return "", nil, err
		}
		id, value = row.ID, row
	case "policies":
		var row academic.Policy
		if err := decode(&row); err != nil {
			return "", nil, err
		}
		row.Status = "published"
		if err := (academic.Bundle{SchemaVersion: 1, Policies: []academic.Policy{row}}).Validate(); err != nil {
			return "", nil, err
		}
		id, value = row.ID, row
	default:
		return "", nil, errors.New("内容类型不存在")
	}
	if !cursorIDPattern.MatchString(id) {
		return "", nil, errors.New("内容 ID 须为字母、数字和连字符")
	}
	encoded, err := json.Marshal(value)
	return id, encoded, err
}

func (a *api) adminTransition(c *gin.Context) {
	kind, id, action := c.Param("kind"), c.Param("id"), c.Param("action")
	if !slices.Contains(catalogKinds, kind) || !slices.Contains([]string{"submit", "approve", "publish", "expire", "rollback", "reopen"}, action) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "运营操作不存在")
		return
	}
	if action == "rollback" && currentUser(c).Role != "admin" {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "回滚需要管理员权限")
		return
	}
	var input struct {
		Version int64 `json:"version"`
		AuditID int64 `json:"auditId"`
	}
	if !readJSON(c, &input) {
		return
	}
	if !a.adminError(c, a.store.TransitionCatalog(c.Request.Context(), currentUser(c).Username, kind, id, action, input.Version, input.AuditID)) {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) adminError(c *gin.Context, err error) bool {
	if errors.Is(err, store.ErrCatalogConflict) {
		respondError(c, http.StatusConflict, "CONFLICT", "内容已更新或审核状态已变化，请重新读取后继续")
		return true
	}
	return a.academicError(c, err, "内容不存在")
}

func (a *api) adminAudit(c *gin.Context) {
	items, err := a.store.CatalogAudit(c.Request.Context(), c.Query("kind"), c.Query("id"), 100, false, currentUser(c).Role == "admin")
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) adminLeads(c *gin.Context) {
	items, err := a.store.CompetitionLeads(c.Request.Context(), 0)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) adminReviewLead(c *gin.Context) {
	var change struct {
		Status string `json:"status"`
		Reply  string `json:"reply"`
	}
	if !readJSON(c, &change) {
		return
	}
	if !slices.Contains([]string{"pending", "reviewing", "resolved", "rejected"}, change.Status) || utf8.RuneCountInString(change.Reply) > 500 {
		validationError(c, "status", "请选择处理状态，回复最多 500 字符")
		return
	}
	if !a.academicError(c, a.store.ReviewCompetitionLead(c.Request.Context(), currentUser(c).Username, c.Param("id"), change.Status, strings.TrimSpace(change.Reply)), "线索不存在") {
		c.Status(http.StatusNoContent)
	}
}
