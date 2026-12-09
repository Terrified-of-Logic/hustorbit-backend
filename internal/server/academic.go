package server

import (
	"database/sql"
	"errors"
	"net/http"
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

func (a *api) saveGrade(c *gin.Context) {
	var input struct {
		CourseID   string   `json:"courseId"`
		Name       string   `json:"name"`
		Term       string   `json:"term"`
		Score      *float64 `json:"score"`
		Credits    *float64 `json:"credits"`
		CourseCode string   `json:"courseCode"`
		Retake     bool     `json:"retake"`
		Category   string   `json:"category"`
	}
	if !readJSON(c, &input) {
		return
	}
	name, term := strings.TrimSpace(input.Name), strings.TrimSpace(input.Term)
	fields := gin.H{}
	if name == "" || utf8.RuneCountInString(name) > 50 {
		fields["name"] = "课程名须为 1–50 个字符"
	}
	if term == "" {
		fields["term"] = "请填写学期"
	}
	if input.Score == nil || *input.Score < 0 || *input.Score > 100 {
		fields["score"] = "请输入 0–100 的百分制成绩"
	}
	if input.Credits == nil || *input.Credits < 0.5 || *input.Credits > 10 {
		fields["credits"] = "请输入 0.5–10 的学分"
	}
	switch input.Category {
	case "", "必修", "限选", "任选", "实践":
	default:
		fields["category"] = "请选择有效课程类别"
	}
	if len(fields) != 0 {
		writeError(c, http.StatusBadRequest, "VALIDATION_FAILED", "成绩字段不合法", gin.H{"fields": fields})
		return
	}
	id := c.Param("id")
	item, err := a.store.SaveGrade(c.Request.Context(), currentUser(c).ID, id, academic.GradeInput{
		Name: name, Term: term, Score: *input.Score, Credits: *input.Credits, Retake: input.Retake, Category: input.Category,
		CourseID: strings.TrimSpace(input.CourseID), CourseCode: strings.TrimSpace(input.CourseCode),
	})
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
	var input academic.ScenarioInput
	if !readJSON(c, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.PolicyID = strings.TrimSpace(input.PolicyID)
	if field, message := scenarioValidation(input); field != "" {
		validationError(c, field, message)
		return
	}
	id := c.Param("id")
	item, err := a.store.SaveScenario(c.Request.Context(), currentUser(c).ID, id, input)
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
