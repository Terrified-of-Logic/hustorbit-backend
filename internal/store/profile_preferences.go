package store

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

var candidateFields = [...]string{"interests", "weeklyHours", "teamPreference", "improveCourses", "target", "recommendationIntent"}

func (p ProfilePreferences) fieldValue(field string) any {
	switch field {
	case "interests":
		if len(p.Interests) == 0 {
			return []string(nil)
		}
		return p.Interests
	case "weeklyHours":
		return p.WeeklyHours
	case "teamPreference":
		return p.TeamPreference
	case "improveCourses":
		if len(p.TargetCourses) == 0 {
			return []string(nil)
		}
		return p.TargetCourses
	case "target":
		return p.WeightedScoreGoal
	case "recommendationIntent":
		return p.WantsPostgraduateRecommendation
	}
	return nil
}

// applyCandidate validates a model or stored JSON value before assigning it.
// During extraction, list additions are merged into the current list for review.
func (p *ProfilePreferences) applyCandidate(field string, raw json.RawMessage, mergeLists bool) bool {
	switch field {
	case "interests", "improveCourses":
		list, maxItems := &p.Interests, 8
		if field == "improveCourses" {
			list, maxItems = &p.TargetCourses, 20
		}
		var incoming []string
		if json.Unmarshal(raw, &incoming) != nil || len(incoming) == 0 || len(incoming) > maxItems {
			return false
		}
		var updated []string
		if mergeLists {
			updated = slices.Clone(*list)
		}
		for _, item := range incoming {
			item = strings.TrimSpace(item)
			if item == "" || utf8.RuneCountInString(item) > 100 {
				return false
			}
			if !slices.Contains(updated, item) {
				updated = append(updated, item)
			}
		}
		if len(updated) > maxItems {
			return false
		}
		*list = updated
	case "weeklyHours", "target":
		var value *float64
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return false
		}
		if field == "weeklyHours" {
			if *value < 0 || *value > 60 {
				return false
			}
			p.WeeklyHours = value
		} else {
			if *value < 60 || *value > 100 || *value*2 != float64(int(*value*2)) {
				return false
			}
			p.WeightedScoreGoal = value
		}
	case "teamPreference":
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		value = strings.TrimSpace(value)
		if value == "" || utf8.RuneCountInString(value) > 50 {
			return false
		}
		p.TeamPreference = value
	case "recommendationIntent":
		var value *bool
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return false
		}
		p.WantsPostgraduateRecommendation = value
	default:
		return false
	}
	return true
}
