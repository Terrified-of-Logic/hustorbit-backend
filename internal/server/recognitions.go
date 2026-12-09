package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/competition"
)

type recognitionItem struct {
	competition.Recognition
	CompetitionID string `json:"competitionId"`
	Historical    bool   `json:"historical"`
}

func (a *api) competitionRecognitions(c *gin.Context) {
	cohort, ok := academicYear(c, "cohort")
	if !ok {
		return
	}
	edition, err := a.store.Competition(c.Request.Context(), c.Param("id"))
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "赛事不存在")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	college := strings.TrimSpace(c.Query("college"))
	items := make([]recognitionItem, 0, len(edition.Recognitions))
	for _, rule := range edition.Recognitions {
		if (college != "" && rule.College != college) || (cohort != 0 && rule.Cohort > cohort) {
			continue
		}
		if rule.Clause.SourceURL == "" {
			for _, source := range edition.Sources {
				if source.ID == rule.Clause.SourceID {
					rule.Clause.SourceURL = source.URL
					break
				}
			}
		}
		items = append(items, recognitionItem{Recognition: rule, CompetitionID: edition.ID,
			Historical: cohort != 0 && rule.Cohort < cohort})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func matchesRecognition(edition competition.Edition, status, college, cohort string) bool {
	if status == "" {
		return true
	}
	found := false
	for _, rule := range edition.Recognitions {
		if (college != "" && rule.College != college) || (cohort != "" && strconv.Itoa(rule.Cohort) != cohort) {
			continue
		}
		if rule.Status == status {
			return true
		}
		found = true
	}
	return !found && status == "unverified"
}
