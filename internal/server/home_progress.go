package server

import (
	"context"
	"math"

	"hustorbit-backend/internal/textmatch"
)

type homeProgress struct {
	CurriculumID string  `json:"curriculumId"`
	Title        string  `json:"title"`
	Earned       float64 `json:"earned"`
	InProgress   float64 `json:"inProgress"`
	Gap          float64 `json:"gap"`
}

func (a *api) homeProgress(ctx context.Context, userID int64) (*homeProgress, error) {
	curriculum, err := a.store.CreditCurriculum(ctx, userID)
	if err != nil || curriculum == nil {
		return nil, err
	}
	grades, err := a.store.Grades(ctx, userID)
	if err != nil {
		return nil, err
	}
	drafts, err := a.store.ManualCourses(ctx, userID)
	if err != nil {
		return nil, err
	}
	memberships, err := a.store.CurriculumMemberships(ctx, userID, curriculum.ID)
	if err != nil {
		return nil, err
	}
	confirmed := map[string]bool{}
	for _, item := range memberships {
		confirmed[item.CourseID] = true
	}
	known := map[string]bool{}
	names := map[string]string{}
	ambiguous := map[string]bool{}
	progress := &homeProgress{CurriculumID: curriculum.ID, Title: curriculum.Major + " · " + curriculum.Version}
	minimum := 0.0
	for _, module := range curriculum.Modules {
		minimum += module.RequiredCredits
		for _, course := range module.Courses {
			if course.CrossListed || course.Code == "" {
				continue
			}
			known[course.Code] = true
			name := textmatch.Normalize(course.Name)
			if previous, ok := names[name]; ok && previous != course.Code {
				ambiguous[name] = true
			}
			names[name] = course.Code
		}
	}
	if req := curriculum.CreditRequirements; req != nil {
		if req.TotalMinCredits != nil {
			minimum = *req.TotalMinCredits
		} else if req.InClassMinCredits != nil {
			minimum = *req.InClassMinCredits
		}
	}
	resolve := func(id, code, name string) string {
		if known[code] {
			return code
		}
		if code == "" && !ambiguous[textmatch.Normalize(name)] {
			if matched := names[textmatch.Normalize(name)]; matched != "" {
				return matched
			}
		}
		if confirmed[id] {
			return id
		}
		return ""
	}
	earned := map[string]float64{}
	for _, grade := range grades {
		if grade.Score < 60 {
			continue
		}
		if key := resolve(grade.ID, grade.CourseCode, grade.Name); key != "" && grade.Credits > earned[key] {
			earned[key] = grade.Credits
		}
	}
	for _, credits := range earned {
		progress.Earned += credits
	}
	progress.Gap = math.Max(0, minimum-progress.Earned)
	pending := map[string]float64{}
	for _, course := range drafts {
		if key := resolve(course.ID, course.CourseCode, course.Name); key != "" && earned[key] == 0 && course.Credits > pending[key] {
			pending[key] = course.Credits
		}
	}
	for _, credits := range pending {
		progress.InProgress += credits
	}
	return progress, nil
}
