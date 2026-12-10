package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

var grades = [...]string{"大一", "大二", "大三", "大四"}

type profileInput struct {
	College               string   `json:"college"`
	Major                 string   `json:"major"`
	EnrollmentYear        int      `json:"enrollmentYear"`
	Grade                 string   `json:"grade"`
	TargetCohort          int      `json:"targetCohort"`
	Interests             []string `json:"interests"`
	CompetitionExperience string   `json:"competitionExperience,omitempty"`
	WeeklyHours           *float64 `json:"weeklyHours,omitempty"`
	TeamPreference        string   `json:"teamPreference,omitempty"`
	ImproveCourses        []string `json:"improveCourses"`
	Target                *float64 `json:"target,omitempty"`
	RecommendationIntent  *bool    `json:"recommendationIntent,omitempty"`
}

type fieldMeta struct {
	Source      string     `json:"source"`
	ConfirmedAt *time.Time `json:"confirmedAt,omitempty"`
	Automatic   bool       `json:"automatic,omitempty"`
	UpdatedAt   *time.Time `json:"updatedAt,omitempty"`
}

type profileResponse struct {
	profileInput
	Meta    map[string]fieldMeta `json:"meta"`
	Version int64                `json:"version"`
}

func (a *api) getMe(c *gin.Context) {
	user := currentUser(c)
	stored, err := a.store.Profile(c.Request.Context(), user.ID)
	var profile *profileResponse
	switch {
	case err == nil:
		profile = profileOf(stored)
	case !errors.Is(err, sql.ErrNoRows):
		a.fail(c, err)
		return
	}
	binding, err := a.store.BingyanBinding(c.Request.Context(), user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	settings, err := a.store.AISettings(c.Request.Context(), user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"account":         accountOf(user),
		"roles":           accountRoles(user.Role),
		"profile":         profile,
		"binding":         presentBinding(binding),
		"consent":         settings.Consent,
		"personalization": settings.Personalization,
	})
}

func (a *api) saveProfile(c *gin.Context) {
	var request struct {
		profileInput
		ProfileVersion *int64 `json:"profileVersion,omitempty"`
	}
	if !readJSON(c, &request) {
		return
	}
	input := request.profileInput
	input.College, input.Major = strings.TrimSpace(input.College), strings.TrimSpace(input.Major)
	if fields := input.validation(); len(fields) != 0 {
		writeError(c, http.StatusBadRequest, "VALIDATION_FAILED", "画像字段不合法", gin.H{"fields": fields})
		return
	}
	var grade int
	for i, label := range grades {
		if input.Grade == label {
			grade = i + 1
		}
	}
	saved, err := a.store.SaveProfile(c.Request.Context(), currentUser(c).ID, store.ProfileInput{
		Department: input.College, Major: input.Major, EntryYear: input.EnrollmentYear,
		GradeOverride: &grade, TargetRecommendationYear: &input.TargetCohort, ExpectedVersion: request.ProfileVersion,
		ProfilePreferences: store.ProfilePreferences{
			Interests: listOrEmpty(input.Interests), CompetitionExperience: input.CompetitionExperience,
			WeeklyHours: input.WeeklyHours, TeamPreference: input.TeamPreference,
			TargetCourses: listOrEmpty(input.ImproveCourses), WeightedScoreGoal: input.Target,
			WantsPostgraduateRecommendation: input.RecommendationIntent,
		},
	})
	if errors.Is(err, store.ErrProfileChanged) {
		respondError(c, http.StatusConflict, "PROFILE_CHANGED", "画像已有更新，请重试保存")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, profileOf(saved))
}

func (p profileInput) validation() gin.H {
	fields := gin.H{}
	if p.College == "" {
		fields["college"] = "请选择学院"
	}
	if p.Major == "" {
		fields["major"] = "请填写专业"
	}
	if p.EnrollmentYear < 2000 || p.EnrollmentYear > 2100 {
		fields["enrollmentYear"] = "入学年份须在 2000–2100 之间"
	}
	if !validGrade(p.Grade) {
		fields["grade"] = "年级须为大一至大四"
	}
	if p.TargetCohort == 0 || p.TargetCohort < p.EnrollmentYear || p.TargetCohort > 9999 {
		fields["targetCohort"] = "推免届别须为不早于入学年份的四位数年份"
	}
	if len(p.Interests) > 8 || hasDuplicates(p.Interests) {
		fields["interests"] = "兴趣最多 8 项且不可重复"
	}
	if utf8.RuneCountInString(p.CompetitionExperience) > 500 {
		fields["competitionExperience"] = "竞赛经历最多 500 个字符"
	}
	if p.WeeklyHours != nil && (*p.WeeklyHours < 0 || *p.WeeklyHours > 60) {
		fields["weeklyHours"] = "每周投入须在 0–60 小时之间"
	}
	if utf8.RuneCountInString(p.TeamPreference) > 50 {
		fields["teamPreference"] = "组队偏好最多 50 个字符"
	}
	if len(p.ImproveCourses) > 20 {
		fields["improveCourses"] = "希望提升的课程最多 20 项"
	}
	if p.Target != nil && (*p.Target < 60 || *p.Target > 100 || *p.Target*2 != float64(int(*p.Target*2))) {
		fields["target"] = "加权目标须在 60–100 之间，步长为 0.5"
	}
	return fields
}

func profileOf(p store.Profile) *profileResponse {
	if p.TargetRecommendationYear == nil {
		return nil
	}
	when := p.UpdatedAt.In(beijing)
	userMeta := fieldMeta{Source: "user", ConfirmedAt: &when}
	gradeMeta := userMeta
	grade := 0
	if p.GradeOverride != nil {
		grade = *p.GradeOverride
	}
	if grade < 1 || grade > len(grades) {
		now := time.Now().In(beijing)
		grade = now.Year() - p.EntryYear + 1
		if now.Month() < time.September {
			grade--
		}
		grade = min(max(grade, 1), len(grades))
		gradeMeta.Source = "derived"
	}
	input := profileInput{
		College: p.Department, Major: p.Major, EnrollmentYear: p.EntryYear,
		Grade: grades[grade-1], TargetCohort: *p.TargetRecommendationYear,
		Interests: listOrEmpty(p.Interests), CompetitionExperience: p.CompetitionExperience,
		WeeklyHours: p.WeeklyHours, TeamPreference: p.TeamPreference,
		ImproveCourses: listOrEmpty(p.TargetCourses), Target: p.WeightedScoreGoal,
		RecommendationIntent: p.WantsPostgraduateRecommendation,
	}
	// Preserve legacy data on disk and only expose fields representable by the contract.
	for field := range input.validation() {
		switch field {
		case "interests":
			input.Interests = []string{}
		case "weeklyHours":
			input.WeeklyHours = nil
		case "target":
			input.Target = nil
		default:
			return nil
		}
	}
	meta := map[string]fieldMeta{
		"college": userMeta, "major": userMeta, "enrollmentYear": userMeta,
		"grade": gradeMeta, "targetCohort": userMeta, "interests": userMeta, "improveCourses": userMeta,
	}
	for field, present := range map[string]bool{
		"competitionExperience": input.CompetitionExperience != "", "weeklyHours": input.WeeklyHours != nil,
		"teamPreference": input.TeamPreference != "", "target": input.Target != nil,
		"recommendationIntent": input.RecommendationIntent != nil,
	} {
		if present {
			meta[field] = userMeta
		}
	}
	for field, stored := range p.FieldMeta {
		if _, present := meta[field]; present {
			when := stored.ConfirmedAt.In(beijing)
			if stored.Automatic {
				meta[field] = fieldMeta{Source: stored.Source, Automatic: true, UpdatedAt: &when}
			} else {
				meta[field] = fieldMeta{Source: stored.Source, ConfirmedAt: &when}
			}
		}
	}
	return &profileResponse{profileInput: input, Meta: meta, Version: p.Version}
}

func validGrade(grade string) bool {
	for _, value := range grades {
		if grade == value {
			return true
		}
	}
	return false
}

func hasDuplicates(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
}

func listOrEmpty(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (a *api) revertProfilePreference(c *gin.Context) {
	field := c.Param("field")
	if !store.IsRevertibleProfileField(field) {
		validationError(c, "field", "请选择可撤销的画像偏好字段")
		return
	}
	profile, value, previousValue, err := a.store.RevertProfilePreference(c.Request.Context(), currentUser(c).ID, field)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		respondError(c, http.StatusNotFound, "NOT_FOUND", "还未填写画像")
	case errors.Is(err, store.ErrNoProfileRevision):
		respondError(c, http.StatusConflict, "PROFILE_NO_REVISION", "该字段没有可恢复的历史值")
	case err != nil:
		a.fail(c, err)
	default:
		c.JSON(http.StatusOK, gin.H{"field": field, "value": value, "previousValue": previousValue, "profile": profileOf(profile)})
	}
}

func (a *api) setPersonalization(c *gin.Context) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !readJSON(c, &input) {
		return
	}
	if input.Enabled == nil {
		validationError(c, "enabled", "请选择是否开启个性化")
		return
	}
	if err := a.store.SetPersonalization(c.Request.Context(), currentUser(c).ID, *input.Enabled); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func accountRoles(role string) []string {
	switch role {
	case "operator":
		return []string{"student", "operator"}
	case "admin":
		return []string{"student", "operator", "admin"}
	default:
		return []string{"student"}
	}
}
