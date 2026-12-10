package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/unicode/norm"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
)

type creditInfo struct {
	Value  *float64 `json:"value"`
	Source string   `json:"source,omitempty"`
	Status string   `json:"status"`
}

type creditCandidate struct {
	Value     float64 `json:"value"`
	Source    string  `json:"source"`
	Basis     string  `json:"basis"`
	Ambiguity string  `json:"ambiguity,omitempty"`
}

type creditResolution struct {
	info       creditInfo
	candidates []creditCandidate
}

type creditContext struct {
	grades        []academic.GradeRecord
	curriculum    *academic.Curriculum
	confirmations map[string]store.CreditConfirmation
	courses       []store.CourseRef
}

func (a *api) loadCreditContext(ctx context.Context, binding store.BingyanBinding) (creditContext, error) {
	var data creditContext
	var err error
	if data.grades, err = a.store.Grades(ctx, binding.UserID); err != nil {
		return data, err
	}
	if data.curriculum, err = a.store.CreditCurriculum(ctx, binding.UserID); err != nil {
		return data, err
	}
	if data.confirmations, err = a.store.CourseCreditConfirmations(ctx, binding.UserID); err != nil {
		return data, err
	}
	data.courses, err = a.store.BingyanCourses(ctx, binding)
	return data, err
}

func normalizedCourseName(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(norm.NFKC.String(value)), ""))
}

func (data creditContext) resolve(refs []store.CourseRef, fromCatalog *creditCandidate) creditResolution {
	ref := refs[0]
	gradeCandidates, codes := data.gradeCandidates(refs)
	curriculumCandidates := data.curriculumCandidates(ref, codes)
	candidates := append(gradeCandidates, curriculumCandidates...)
	confirmed, manuallyConfirmed := data.confirmations[ref.ID]
	if manuallyConfirmed && !hasCreditCandidate(candidates, confirmed) {
		candidates = append(candidates, creditCandidate{Value: confirmed.Value, Source: confirmed.Source, Basis: "学生已确认的学分"})
	}
	if fromCatalog != nil {
		candidates = append(candidates, *fromCatalog)
	}
	result := creditResolution{info: creditInfo{Status: "missing"}, candidates: candidates}
	switch {
	case len(gradeCandidates) == 1 && gradeCandidates[0].Ambiguity == "":
		result.info = confirmedCredit(gradeCandidates[0].Value, "transcript")
	case manuallyConfirmed:
		result.info = confirmedCredit(confirmed.Value, confirmed.Source)
	case len(gradeCandidates) == 0 && len(curriculumCandidates) == 1 && curriculumCandidates[0].Ambiguity == "":
		result.info = confirmedCredit(curriculumCandidates[0].Value, "curriculum")
	case len(candidates) != 0:
		first := candidates[0]
		result.info = creditInfo{Value: &first.Value, Source: first.Source, Status: "candidate"}
	}
	return result
}

func (data creditContext) gradeCandidates(refs []store.CourseRef) ([]creditCandidate, map[string]bool) {
	ref := refs[0]
	name := normalizedCourseName(ref.Name)
	terms := make(map[string]bool)
	for _, row := range refs {
		if row.Term != "" {
			terms[row.Term] = true
		}
	}
	var exact, nameMatches []academic.GradeRecord
	for _, grade := range data.grades {
		if len(terms) > 0 && !terms[grade.Term] {
			continue
		}
		if grade.CourseID == ref.ID {
			exact = append(exact, grade)
		} else if grade.CourseID == "" && normalizedCourseName(grade.Name) == name {
			nameMatches = append(nameMatches, grade)
		}
	}
	samples, basis, ambiguity := exact, "课程 ID 匹配的已确认成绩", ""
	if len(samples) == 0 {
		samples, basis = nameMatches, "课程名匹配的已确认成绩"
		if len(terms) != 1 {
			ambiguity = "课程学期尚未明确，需要核对成绩记录"
		}
		for _, other := range data.courses {
			if other.ID != ref.ID && normalizedCourseName(other.Name) == name &&
				(other.Term == "" || len(terms) == 0 || terms[other.Term]) {
				ambiguity = "发现同名课程，需要核对任课教师"
				break
			}
		}
	}
	candidates := make([]creditCandidate, 0, len(samples))
	codes := make(map[string]bool)
	seen := make(map[float64]bool)
	for _, grade := range samples {
		if grade.CourseCode != "" {
			codes[grade.CourseCode] = true
		}
		if !seen[grade.Credits] {
			seen[grade.Credits] = true
			candidates = append(candidates, creditCandidate{Value: grade.Credits, Source: "transcript", Basis: basis, Ambiguity: ambiguity})
		}
	}
	if len(candidates) > 1 {
		for i := range candidates {
			candidates[i].Ambiguity = "成绩记录的学分不一致，需要核对修读记录"
		}
	}
	return candidates, codes
}

func (data creditContext) curriculumCandidates(ref store.CourseRef, codes map[string]bool) []creditCandidate {
	if data.curriculum == nil {
		return nil
	}
	var exact, names []creditCandidate
	seen := make(map[string]bool)
	name := normalizedCourseName(ref.Name)
	for _, module := range data.curriculum.Modules {
		for _, course := range module.Courses {
			key := course.CourseKey
			if key == "" {
				key = course.Code
			}
			if course.CrossListed || seen[key] || !validCredits(course.Credits) {
				continue
			}
			seen[key] = true
			candidate := creditCandidate{Value: course.Credits, Source: "curriculum",
				Basis: data.curriculum.Version + "培养方案：" + course.Name + "（" + course.Code + "）"}
			if codes[course.Code] {
				exact = append(exact, candidate)
			} else if name == normalizedCourseName(course.Name) {
				names = append(names, candidate)
			}
		}
	}
	result := exact
	if len(result) == 0 && len(codes) == 0 {
		result = names
	}
	if len(result) > 1 {
		for i := range result {
			result[i].Ambiguity = "适用培养方案包含多个候选课程，需要核对课程代码"
		}
	} else if len(exact) == 0 && len(result) == 1 {
		for _, other := range data.courses {
			if other.ID != ref.ID && normalizedCourseName(other.Name) == name &&
				(ref.Term == "" || other.Term == "" || ref.Term == other.Term) {
				result[0].Ambiguity = "发现同名课程，需要核对课程代码和任课教师"
				break
			}
		}
	}
	return result
}

func hasCreditCandidate(items []creditCandidate, choice store.CreditConfirmation) bool {
	return slices.ContainsFunc(items, func(item creditCandidate) bool {
		return item.Source == choice.Source && item.Value == choice.Value
	})
}

func confirmedCredit(value float64, source string) creditInfo {
	return creditInfo{Value: &value, Source: source, Status: "confirmed"}
}

func validCredits(value float64) bool { return value >= 0.5 && value <= 10 }

func (a *api) courseAccess(c *gin.Context) (store.BingyanBinding, []store.CourseRef, bool) {
	ctx := c.Request.Context()
	binding, err := a.store.BingyanBinding(ctx, currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return binding, nil, false
	}
	courses, err := a.store.BingyanCourses(ctx, binding)
	if err != nil {
		a.fail(c, err)
		return binding, nil, false
	}
	id := c.Param("courseId")
	courses = slices.DeleteFunc(courses, func(course store.CourseRef) bool { return course.ID != id })
	if len(courses) == 0 {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "当前账号未找到该课程")
		return binding, nil, false
	}
	return binding, courses, true
}

func (a *api) courseCredits(c *gin.Context) {
	binding, refs, ok := a.courseAccess(c)
	if !ok {
		return
	}
	data, candidate, err := a.courseCreditInputs(c, binding, refs, true)
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	resolved := data.resolve(refs, candidate)
	c.JSON(http.StatusOK, gin.H{"courseId": refs[0].ID, "candidates": resolved.candidates})
}

func (a *api) confirmCourseCredits(c *gin.Context) {
	var input struct {
		Value  *float64 `json:"value"`
		Source string   `json:"source"`
	}
	if !readJSON(c, &input) {
		return
	}
	if input.Value == nil || !validCredits(*input.Value) {
		validationError(c, "value", "学分须在 0.5–10 之间")
		return
	}
	switch input.Source {
	case "transcript", "curriculum", "catalog", "user":
	default:
		validationError(c, "source", "请选择有效的学分来源")
		return
	}
	binding, refs, ok := a.courseAccess(c)
	if !ok {
		return
	}
	data, candidate, err := a.courseCreditInputs(c, binding, refs, input.Source == "catalog")
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	choice := store.CreditConfirmation{Value: *input.Value, Source: input.Source}
	resolved := data.resolve(refs, candidate)
	if choice.Source != "user" && !hasCreditCandidate(resolved.candidates, choice) {
		validationError(c, "value", "该来源没有匹配的候选学分")
		return
	}
	if resolved.info.Status == "confirmed" && resolved.info.Source == "transcript" && *resolved.info.Value != choice.Value {
		validationError(c, "value", "学分与已确认成绩记录不一致，请先核对成绩")
		return
	}
	if err := a.store.ConfirmCourseCredit(c.Request.Context(), binding, refs[0].ID, choice); err != nil {
		a.bingyanError(c, err)
		return
	}
	data.confirmations[refs[0].ID] = choice
	c.JSON(http.StatusOK, data.resolve(refs, candidate).info)
}

func (a *api) courseCreditInputs(c *gin.Context, binding store.BingyanBinding, refs []store.CourseRef, includeCatalog bool) (creditContext, *creditCandidate, error) {
	data, err := a.loadCreditContext(c.Request.Context(), binding)
	if err != nil || !includeCatalog {
		return data, nil, err
	}
	detail, _, err := a.fetchCourseDetail(c.Request.Context(), binding, refs[0])
	var issue *bingyan.Issue
	if errors.As(err, &issue) {
		// The catalog is supplementary; verified local evidence remains available.
		return data, nil, nil
	}
	if err != nil || detail.Credit == nil || !validCredits(*detail.Credit) {
		return data, nil, err
	}
	return data, &creditCandidate{Value: *detail.Credit, Source: "catalog", Basis: "冰岩课程详情提供的参考学分"}, nil
}

func (a *api) resetCourseCredit(c *gin.Context) {
	binding, refs, ok := a.courseAccess(c)
	if !ok {
		return
	}
	if err := a.store.ClearCourseCredit(c.Request.Context(), binding, refs[0].ID); err != nil {
		a.bingyanError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
