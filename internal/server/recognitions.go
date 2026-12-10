package server

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

type recognitionScope struct {
	college, major string
	cohort         int
	// profile is the stored profile, kept so ranking can read the preference
	// fields the recognition scope itself does not use.
	profile store.Profile
}

type recognitionItem struct {
	competition.Recognition
	CompetitionID   string `json:"competitionId"`
	CompetitionName string `json:"competitionName"`
	Historical      bool   `json:"historical"`
}

func (a *api) recognitionScope(c *gin.Context) (recognitionScope, bool) {
	cohort, ok := academicYear(c, "cohort")
	if !ok {
		return recognitionScope{}, false
	}
	scope := recognitionScope{college: strings.TrimSpace(c.Query("college")), major: strings.TrimSpace(c.Query("major")), cohort: cohort}
	profile, err := a.store.Profile(c.Request.Context(), currentUser(c).ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(c, err)
		return scope, false
	}
	scope.profile = profile
	if scope.college == "" {
		scope.college = profile.Department
	}
	if scope.major == "" && scope.college == profile.Department {
		scope.major = profile.Major
	}
	if scope.cohort == 0 && profile.TargetRecommendationYear != nil {
		scope.cohort = *profile.TargetRecommendationYear
	}
	return scope, true
}

func scopeOfProfile(profile store.Profile) recognitionScope {
	scope := recognitionScope{college: profile.Department, major: profile.Major, profile: profile}
	if profile.TargetRecommendationYear != nil {
		scope.cohort = *profile.TargetRecommendationYear
	}
	return scope
}

func (s recognitionScope) matches(rule competition.Recognition) bool {
	return (s.college == "" || s.college == rule.College) &&
		(len(rule.Majors) == 0 || (s.major != "" && slices.Contains(rule.Majors, s.major))) &&
		(s.cohort == 0 || rule.Cohort <= s.cohort)
}

func recognitionItems(edition competition.Edition, scope recognitionScope, history bool) []recognitionItem {
	items := make([]recognitionItem, 0, len(edition.Recognitions))
	for _, rule := range edition.Recognitions {
		if !scope.matches(rule) {
			continue
		}
		historical := scope.cohort != 0 && rule.Cohort < scope.cohort
		if historical && !history {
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
		items = append(items, recognitionItem{Recognition: rule, CompetitionID: edition.ID, CompetitionName: edition.Name, Historical: historical})
	}
	slices.SortStableFunc(items, func(a, b recognitionItem) int { return b.Cohort - a.Cohort })
	return items
}

func (a *api) competitionRecognitions(c *gin.Context) {
	scope, ok := a.recognitionScope(c)
	if !ok {
		return
	}
	edition, err := a.store.Competition(c.Request.Context(), c.Param("id"))
	if !a.academicError(c, err, "赛事不存在") {
		c.JSON(http.StatusOK, gin.H{"items": recognitionItems(edition.Edition, scope, true)})
	}
}

func (a *api) recommendation(c *gin.Context) {
	scope, ok := a.recognitionScope(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	policies := []academic.Policy{}
	var err error
	if scope.college != "" && scope.cohort != 0 {
		policies, err = a.store.Policies(ctx, scope.college, scope.cohort)
		if err != nil {
			a.fail(c, err)
			return
		}
	}
	general, err := a.store.GeneralPolicy(ctx)
	if err != nil {
		a.fail(c, err)
		return
	}
	editions, err := a.store.Competitions(ctx)
	if err != nil {
		a.fail(c, err)
		return
	}
	items := []recognitionItem{}
	if scope.college != "" && scope.cohort != 0 {
		for _, edition := range editions {
			items = append(items, recognitionItems(edition.Edition, scope, true)...)
		}
	}
	c.JSON(http.StatusOK, gin.H{"college": scope.college, "major": scope.major, "cohort": scope.cohort,
		"policies": policies, "generalPolicy": general, "items": items})
}

func matchesRecognition(items []recognitionItem, status string) bool {
	if status == "" {
		return true
	}
	if len(items) == 0 {
		return status == "unverified"
	}
	return slices.ContainsFunc(items, func(item recognitionItem) bool { return item.Status == status })
}

func listedRecognition(items []recognitionItem) bool {
	return slices.ContainsFunc(items, func(item recognitionItem) bool { return item.Status == "listed" || item.Status == "applicable" })
}
