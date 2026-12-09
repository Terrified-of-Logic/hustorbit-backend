package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) getProfile(c *gin.Context) {
	profile, err := a.store.Profile(c.Request.Context(), currentUser(c).ID)
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "尚未填写画像")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, profile)
}

func (a *api) putProfile(c *gin.Context) {
	var input store.ProfileInput
	if !readJSON(c, &input) {
		return
	}
	if err := normalizeProfile(&input); err != nil {
		validationError(c, "profile", err.Error())
		return
	}
	profile, err := a.store.SaveProfile(c.Request.Context(), currentUser(c).ID, input)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, profile)
}

func normalizeProfile(input *store.ProfileInput) error {
	input.Department = strings.TrimSpace(input.Department)
	input.Major = strings.TrimSpace(input.Major)
	input.CompetitionExperience = strings.TrimSpace(input.CompetitionExperience)
	input.TeamPreference = strings.TrimSpace(input.TeamPreference)
	switch {
	case input.Department == "" || utf8.RuneCountInString(input.Department) > 100:
		return errors.New("department must contain 1–100 characters")
	case input.Major == "" || utf8.RuneCountInString(input.Major) > 100:
		return errors.New("major must contain 1–100 characters")
	case input.EntryYear < 1900 || input.EntryYear > 9999:
		return errors.New("entry_year must be a four-digit year from 1900")
	case input.GradeOverride != nil && (*input.GradeOverride < 1 || *input.GradeOverride > 10):
		return errors.New("grade_override must be between 1 and 10")
	case input.TargetRecommendationYear != nil && (*input.TargetRecommendationYear < input.EntryYear || *input.TargetRecommendationYear > 9999):
		return errors.New("target_recommendation_year must be a four-digit year at or after entry_year")
	case input.WeeklyHours != nil && (*input.WeeklyHours < 0 || *input.WeeklyHours > 168):
		return errors.New("weekly_hours must be between 0 and 168")
	case input.WeightedScoreGoal != nil && (*input.WeightedScoreGoal < 0 || *input.WeightedScoreGoal > 100):
		return errors.New("weighted_score_goal must be between 0 and 100")
	case utf8.RuneCountInString(input.CompetitionExperience) > 500:
		return errors.New("competition_experience must be at most 500 characters")
	}
	switch input.TeamPreference {
	case "", "solo", "team", "either":
	default:
		return errors.New("team_preference must be solo, team, or either")
	}

	var err error
	input.Interests, err = normalizeProfileList(input.Interests)
	if err != nil {
		return fmt.Errorf("interests %w", err)
	}
	input.TargetCourses, err = normalizeProfileList(input.TargetCourses)
	if err != nil {
		return fmt.Errorf("target_courses %w", err)
	}
	return nil
}

func normalizeProfileList(values []string) ([]string, error) {
	if len(values) > 20 {
		return nil, errors.New("must contain at most 20 entries")
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || utf8.RuneCountInString(value) > 100 {
			return nil, errors.New("entries must contain 1–100 characters")
		}
		result = append(result, value)
	}
	return result, nil
}
