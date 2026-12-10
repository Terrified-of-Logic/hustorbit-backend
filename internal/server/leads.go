package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) submitCompetitionLead(c *gin.Context) {
	var item store.CompetitionLead
	if !readJSON(c, &item) {
		return
	}
	item.Title, item.URL, item.Description = strings.TrimSpace(item.Title), strings.TrimSpace(item.URL), strings.TrimSpace(item.Description)
	if (item.Kind != "new" && item.Kind != "correction") || !validText(item.Title, 100) || !validText(item.URL, 1024) || !isWebURL(item.URL) || !validText(item.Description, 1000) {
		validationError(c, "lead", "请选择线索类型，填写标题、公开来源链接和说明")
		return
	}
	item, err := a.store.CreateCompetitionLead(c.Request.Context(), currentUser(c).ID, item)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, item)
}

func (a *api) myCompetitionLeads(c *gin.Context) {
	items, err := a.store.CompetitionLeads(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
