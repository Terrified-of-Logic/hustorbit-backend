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
	policy         *academic.Policy
	// profile is the stored profile, kept so ranking can read the preference
	// fields the recognition scope itself does not use.
	profile store.Profile
}

type recognitionItem struct {
	competition.Recognition
	CompetitionID   string `json:"competitionId"`
	CompetitionName string `json:"competitionName"`
	Historical      bool   `json:"historical"`
	Reference       bool   `json:"reference,omitempty"`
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
	scope.policy, err = a.store.ApplicablePolicy(c.Request.Context(), scope.college, scope.cohort)
	if err != nil {
		a.fail(c, err)
		return scope, false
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

func (s recognitionScope) complete() bool {
	return s.college != "" && s.major != "" && s.cohort != 0
}

func (s recognitionScope) matches(rule competition.Recognition) bool {
	return (s.college == "" || s.college == rule.College) &&
		(len(rule.Majors) == 0 || (s.major != "" && slices.Contains(rule.Majors, s.major))) &&
		(s.cohort == 0 || rule.Cohort <= s.cohort)
}

func recognitionItems(edition competition.Edition, scope recognitionScope, history bool) []recognitionItem {
	items := make([]recognitionItem, 0, len(edition.Recognitions))
	if !history && (scope.college == "" || scope.cohort == 0) {
		return items
	}
	for _, rule := range edition.Recognitions {
		if !scope.matches(rule) {
			continue
		}
		historical := scope.cohort != 0 && rule.Cohort < scope.cohort
		reference := historical && scope.policy != nil && scope.policy.Cohort == rule.Cohort &&
			scope.policy.ReferenceThrough >= scope.cohort
		if historical && !history && !reference {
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
		items = append(items, recognitionItem{Recognition: rule, CompetitionID: edition.ID, CompetitionName: edition.Name,
			Historical: historical, Reference: reference})
	}
	if policy := scope.policy; policy != nil && policy.RewardSource != nil {
		for _, rule := range policy.RewardRules {
			if rule.CompetitionID != edition.CompetitionID {
				continue
			}
			items = append(items, recognitionItem{
				Recognition: competition.Recognition{
					ID: policy.ID + "-" + strings.ToLower(rule.Code), College: policy.College, Cohort: policy.Cohort,
					Status: "applicable", Conditions: append([]string{rule.Summary}, policy.RewardNotes...),
					Clause: competition.RecognitionClause{
						SourceID: policy.RewardSource.SourceID, SourceURL: policy.RewardSource.SourceURL,
						Section: policy.RewardSource.Section + " · " + rule.Code,
					},
				},
				CompetitionID: edition.ID, CompetitionName: edition.Name,
				Historical: policy.Cohort < scope.cohort, Reference: policy.Cohort < scope.cohort,
			})
		}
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
	policies, historical := []academic.Policy{}, []academic.Policy{}
	if scope.college != "" && scope.cohort != 0 {
		collegePolicies, err := a.store.Policies(ctx, scope.college, 0)
		if err != nil {
			a.fail(c, err)
			return
		}
		if scope.policy != nil {
			policies = append(policies, *scope.policy)
		}
		for _, policy := range collegePolicies {
			if scope.policy != nil && policy.ID == scope.policy.ID {
				continue
			}
			if policy.Cohort == scope.cohort {
				policies = append(policies, policy)
			} else if policy.Status == "published" && policy.Cohort < scope.cohort {
				historical = append(historical, policy)
			}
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
		editionScope := scope
		editionScope.policy = nil // Policy reward rules are already included with their source.
		for _, edition := range editions {
			items = append(items, recognitionItems(edition.Edition, editionScope, true)...)
		}
	}
	c.JSON(http.StatusOK, gin.H{"college": scope.college, "major": scope.major, "cohort": scope.cohort,
		"policies": policies, "historicalPolicies": historical, "generalPolicy": general, "items": items})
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

func recognitionStatus(items []recognitionItem) string {
	status := ""
	for _, item := range items {
		switch item.Status {
		case "listed", "applicable":
			if !item.Reference {
				return item.Status
			}
			if status == "" {
				status = "reference"
			}
		case "excluded":
			if !item.Reference {
				status = "excluded"
			}
		}
	}
	return status
}

func listedRecognition(status string) bool {
	return status == "listed" || status == "applicable" || status == "reference"
}
