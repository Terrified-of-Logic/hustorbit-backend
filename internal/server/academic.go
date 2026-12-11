package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/store"
)

func (a *api) listCurricula(c *gin.Context) {
	college := strings.TrimSpace(c.Query("college"))
	if college == "" {
		validationError(c, "college", "请提供学院")
		return
	}
	year, ok := academicYear(c, "enrollmentYear")
	if !ok {
		return
	}
	items, err := a.store.Curricula(c.Request.Context(), currentUser(c).ID, college,
		strings.TrimSpace(c.Query("major")), year, strings.TrimSpace(c.Query("direction")))
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) getCurriculum(c *gin.Context) {
	item, err := a.store.Curriculum(c.Request.Context(), c.Param("id"))
	if a.academicError(c, err, "培养方案不存在") {
		return
	}
	c.JSON(http.StatusOK, item)
}

func (a *api) selectCurriculum(c *gin.Context) {
	var input struct {
		ID string `json:"curriculumId"`
	}
	if !readJSON(c, &input) {
		return
	}
	if strings.TrimSpace(input.ID) == "" {
		validationError(c, "curriculumId", "请选择培养方案")
		return
	}
	if a.academicError(c, a.store.SelectCurriculum(c.Request.Context(), currentUser(c).ID, input.ID), "可选培养方案不存在") {
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) listPolicies(c *gin.Context) {
	cohort, ok := academicYear(c, "cohort")
	if !ok {
		return
	}
	college := strings.TrimSpace(c.Query("college"))
	items, err := a.store.Policies(c.Request.Context(), college, cohort)
	if err != nil {
		a.fail(c, err)
		return
	}
	if !slices.ContainsFunc(items, func(policy academic.Policy) bool { return policy.Status == "published" }) {
		policy, err := a.store.ApplicablePolicy(c.Request.Context(), college, cohort)
		if err != nil {
			a.fail(c, err)
			return
		}
		if policy != nil {
			items = append(items, *policy)
		}
	}
	if len(items) == 0 && college != "" && cohort != 0 {
		items = append(items, academic.Policy{
			ID: "unverified", College: college, Cohort: cohort, Status: "unverified",
			IncludedCategories: []string{}, Precision: 2, Clauses: []academic.Clause{},
			Notes: []string{"该学院与届别的学业口径待核实，可先选用通用估算。"},
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) getGeneralPolicy(c *gin.Context) {
	item, err := a.store.GeneralPolicy(c.Request.Context())
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func academicYear(c *gin.Context, key string) (int, bool) {
	raw := c.Query(key)
	if raw == "" {
		return 0, true
	}
	year, err := strconv.Atoi(raw)
	if err != nil || len(raw) != 4 || year < 1900 || year > 9999 {
		validationError(c, key, "请提供四位数年份")
		return 0, false
	}
	return year, true
}

func (a *api) listGrades(c *gin.Context) {
	items, err := a.store.Grades(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	for i := range items {
		items[i].ConfirmedAt = items[i].ConfirmedAt.In(beijing)
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

type gradeRequest struct {
	CourseID   string   `json:"courseId"`
	Name       string   `json:"name"`
	Term       string   `json:"term"`
	Score      *float64 `json:"score"`
	Credits    *float64 `json:"credits"`
	CourseCode string   `json:"courseCode"`
	Retake     bool     `json:"retake"`
	Category   string   `json:"category"`
	Instructor string   `json:"instructor"`
	GradeLabel string   `json:"gradeLabel"`
	GradedOn   string   `json:"gradedOn"`
}

func (a *api) saveGrade(c *gin.Context) {
	var input gradeRequest
	if !readJSON(c, &input) {
		return
	}
	scale, err := a.gradeScale(c)
	if err != nil {
		a.fail(c, err)
		return
	}
	grade, fields := validateGrade(input, scale)
	if len(fields) != 0 {
		writeError(c, http.StatusBadRequest, "VALIDATION_FAILED", "成绩字段不合法", gin.H{"fields": fields})
		return
	}
	id := c.Param("id")
	item, err := a.store.SaveGrade(c.Request.Context(), currentUser(c).ID, id, grade)
	if a.academicError(c, err, "成绩记录不存在") {
		return
	}
	item.ConfirmedAt = item.ConfirmedAt.In(beijing)
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	c.JSON(status, item)
}

func (a *api) gradeScale(c *gin.Context) (map[string]float64, error) {
	ctx := c.Request.Context()
	profile, err := a.store.Profile(ctx, currentUser(c).ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	scope := scopeOfProfile(profile)
	if scope.cohort == 0 {
		return nil, nil
	}
	policy, err := a.store.ApplicablePolicy(ctx, scope.college, scope.cohort)
	if err != nil || policy == nil {
		return nil, err
	}
	return policy.GradeScaleValues, nil
}

func validateGrade(input gradeRequest, scale map[string]float64) (academic.GradeInput, gin.H) {
	fields := gin.H{}
	name, term := strings.TrimSpace(input.Name), strings.TrimSpace(input.Term)
	gradeLabel := strings.TrimSpace(input.GradeLabel)
	if !validText(name, 50) {
		fields["name"] = "课程名须为 1–50 个字符"
	}
	if !validText(term, 30) {
		fields["term"] = "请填写学期"
	}
	var score, credits float64
	switch {
	case gradeLabel != "":
		value, ok := scale[gradeLabel]
		if !ok {
			fields["gradeLabel"] = "当前适用口径没有该等级的换算值，请输入百分制分数"
		}
		score = value
	case input.Score == nil || !validScore(*input.Score):
		fields["score"] = "请输入 0–100 的百分制成绩"
	default:
		score = *input.Score
	}
	if input.Credits == nil || !validCredits(*input.Credits) {
		fields["credits"] = "学分须大于 0 且不超过 60"
	} else {
		credits = *input.Credits
	}
	if !validCategory(input.Category, true) {
		fields["category"] = "请选择有效课程类别"
	}
	if utf8.RuneCountInString(input.Instructor) > 80 {
		fields["instructor"] = "教师名最多 80 字符"
	}
	if input.GradedOn != "" && !validDateOnly(input.GradedOn) {
		fields["gradedOn"] = "请选择有效出分日期"
	}
	return academic.GradeInput{Name: name, Term: term, Score: score, Credits: credits, Retake: input.Retake, Category: input.Category,
		CourseID: strings.TrimSpace(input.CourseID), CourseCode: strings.TrimSpace(input.CourseCode), Instructor: strings.TrimSpace(input.Instructor),
		GradeLabel: gradeLabel, GradedOn: input.GradedOn}, fields
}

func validScore(value float64) bool { return value >= 0 && value <= 100 }

func (a *api) deleteGrade(c *gin.Context) {
	err := a.store.DeleteGrade(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if !a.academicError(c, err, "成绩记录不存在") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) listScenarios(c *gin.Context) {
	items, err := a.store.Scenarios(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	for i := range items {
		items[i].UpdatedAt = items[i].UpdatedAt.In(beijing)
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) saveScenario(c *gin.Context) {
	var request struct {
		academic.ScenarioInput
		RequestID string `json:"requestId,omitempty"`
	}
	if !readJSON(c, &request) {
		return
	}
	input := request.ScenarioInput
	input.Name = strings.TrimSpace(input.Name)
	input.PolicyID = strings.TrimSpace(input.PolicyID)
	if field, message := scenarioValidation(input); field != "" {
		validationError(c, field, message)
		return
	}
	id := c.Param("id")
	userID := currentUser(c).ID
	var createID string
	if request.RequestID != "" {
		if id != "" || !aiSessionID.MatchString(request.RequestID) {
			validationError(c, "requestId", "创建场景的请求标识须为 1–64 位字母、数字、连字符或下划线")
			return
		}
		digest := hmac.New(sha256.New, a.signingKey)
		fmt.Fprintf(digest, "scenario:%d:%s", userID, request.RequestID)
		createID = "sc_" + hex.EncodeToString(digest.Sum(nil))
	}
	item, err := a.store.SaveScenario(c.Request.Context(), userID, id, input, createID)
	if errors.Is(err, store.ErrScenarioPolicy) {
		validationError(c, "policyId", "请选择已发布的口径或使用通用估算")
		return
	}
	if a.academicError(c, err, "推演场景不存在") {
		return
	}
	item.UpdatedAt = item.UpdatedAt.In(beijing)
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	c.JSON(status, item)
}

func scenarioValidation(input academic.ScenarioInput) (field, message string) {
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 50 {
		return "name", "场景名称须为 1–50 个字符"
	}
	if input.CourseIDs == nil {
		return "courseIds", "请提供课程数组"
	}
	if input.Expected == nil {
		return "expected", "请提供预期成绩对象"
	}
	selected := make(map[string]bool, len(input.CourseIDs))
	for _, id := range input.CourseIDs {
		if strings.TrimSpace(id) == "" || selected[id] {
			return "courseIds", "课程 ID 不可为空或重复"
		}
		selected[id] = true
	}
	for id, score := range input.Expected {
		if !selected[id] || score < 0 || score > 100 {
			return "expected", "预期成绩须属于所选课程，且在 0–100 之间"
		}
	}
	return "", ""
}

func (a *api) deleteScenario(c *gin.Context) {
	err := a.store.DeleteScenario(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if !a.academicError(c, err, "推演场景不存在") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) academicError(c *gin.Context, err error, notFound string) bool {
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", notFound)
	} else if err != nil {
		a.fail(c, err)
	}
	return err != nil
}
