package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *api) exportPersonalData(c *gin.Context) {
	ctx := c.Request.Context()
	user := currentUser(c)
	records, err := a.store.ExportPersonalData(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	profile, err := a.store.Profile(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="hustorbit-data.json"`)
	c.JSON(http.StatusOK, gin.H{"account": accountOf(user), "profile": profileOf(profile), "records": records, "exportedAt": time.Now().In(beijing)})
}

func (a *api) clearPersonalData(c *gin.Context) {
	scope := c.Param("scope")
	switch scope {
	case "grades", "plans", "scenarios", "conversations", "profile-fields":
	default:
		validationError(c, "scope", "请选择可以删除的数据")
		return
	}
	if err := a.store.ClearPersonalData(c.Request.Context(), currentUser(c).ID, scope); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) deleteAccount(c *gin.Context) {
	if !a.academicError(c, a.store.DeleteAccount(c.Request.Context(), currentUser(c).ID), "未找到账号") {
		a.setCookie(c, "", -1, time.Unix(1, 0))
		c.Status(http.StatusNoContent)
	}
}
