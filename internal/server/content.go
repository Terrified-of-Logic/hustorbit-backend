package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/academic"
)

func (a *api) publicCompetitions(c *gin.Context) {
	editions, err := a.store.Competitions(c.Request.Context())
	if err != nil {
		a.fail(c, err)
		return
	}
	now := time.Now()
	items := make([]competitionItem, 0, len(editions))
	for _, edition := range editions {
		if item, visible := toCompetitionItem(edition.Edition, now); visible {
			items = append(items, item)
		}
	}
	a.publicContent(c, items)
}

func (a *api) publicCurricula(c *gin.Context) {
	items, err := a.store.PublicCurricula(c.Request.Context(), c.Param("college"))
	if err != nil {
		a.fail(c, err)
		return
	}
	if len(items) == 0 {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "该学院暂无已发布培养方案")
		return
	}
	a.publicContent(c, items)
}

func (a *api) publicPolicies(c *gin.Context) {
	items, err := a.store.Policies(c.Request.Context(), c.Param("college"), 0)
	if err != nil {
		a.fail(c, err)
		return
	}
	published := make([]academic.Policy, 0, len(items))
	for _, item := range items {
		if item.Status == "published" {
			published = append(published, item)
		}
	}
	if len(published) == 0 {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "该学院暂无已发布推免细则")
		return
	}
	a.publicContent(c, published)
}

func (a *api) publicContent(c *gin.Context, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		a.fail(c, err)
		return
	}
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(body))
	c.Header("ETag", tag)
	c.Header("Cache-Control", "public, max-age=60")
	for value := range strings.SplitSeq(c.GetHeader("If-None-Match"), ",") {
		value = strings.TrimPrefix(strings.TrimSpace(value), "W/")
		if value == tag || value == "*" {
			c.Status(http.StatusNotModified)
			return
		}
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func (a *api) collegeDirectory(c *gin.Context) {
	items, err := a.store.CollegeDirectory(c.Request.Context())
	if err != nil {
		a.fail(c, err)
		return
	}
	a.publicContent(c, items)
}
