package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *api) listFavorites(c *gin.Context) {
	editions, err := a.store.Favorites(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	items := make([]competitionItem, 0, len(editions))
	now := time.Now()
	for _, edition := range editions {
		if item, visible := toCompetitionItem(edition.Edition, now); visible {
			items = append(items, item)
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) updateFavorite(c *gin.Context) {
	favorite := c.Request.Method == http.MethodPost
	err := a.store.SetFavorite(c.Request.Context(), currentUser(c).ID, c.Param("id"), favorite)
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "赛事不存在")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
