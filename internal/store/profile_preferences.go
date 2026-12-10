package store

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

var candidateFields = [...]string{"interests", "weeklyHours", "teamPreference", "improveCourses", "target", "recommendationIntent"}

// Candidate operations. List fields take add, remove and set; scalar fields
// only take set, because a scalar has no membership to change.
const (
	OpAdd    = "add"
	OpRemove = "remove"
	OpSet    = "set"
)

// Candidate scopes. A week-scoped candidate never changes the long-term
// profile: accepting it only records hours for one calendar week.
const (
	ScopeProfile = "profile"
	ScopeWeek    = "week"
)

func isListField(field string) bool { return field == "interests" || field == "improveCourses" }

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

// parseList validates a list value: 1–max non-empty items of at most 100 runes.
func parseList(raw json.RawMessage, max int) ([]string, bool) {
	var incoming []string
	if json.Unmarshal(raw, &incoming) != nil || len(incoming) == 0 || len(incoming) > max {
		return nil, false
	}
	items := make([]string, 0, len(incoming))
	for _, item := range incoming {
		item = strings.TrimSpace(item)
		if item == "" || utf8.RuneCountInString(item) > 100 || slices.Contains(items, item) {
			return nil, false
		}
		items = append(items, item)
	}
	return items, true
}

// applyScalar validates and assigns one scalar preference field.
func (p *ProfilePreferences) applyScalar(field string, raw json.RawMessage) bool {
	switch field {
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

// listFor returns the list a field stores and its item limit.
func (p *ProfilePreferences) listFor(field string) (*[]string, int) {
	if field == "improveCourses" {
		return &p.TargetCourses, 20
	}
	return &p.Interests, 8
}

// applyListOp applies one list operation to a list field. remove drops the
// named items and reports false when none of them was there.
func (p *ProfilePreferences) applyListOp(field, op string, raw json.RawMessage) bool {
	if !isListField(field) {
		return false
	}
	list, max := p.listFor(field)
	items, ok := parseList(raw, max)
	if !ok {
		return false
	}
	switch op {
	case OpSet:
		*list = items
	case OpAdd:
		updated := slices.Clone(*list)
		for _, item := range items {
			if !slices.Contains(updated, item) {
				updated = append(updated, item)
			}
		}
		if len(updated) > max {
			return false
		}
		*list = updated
	case OpRemove:
		updated := slices.Clone(*list)
		removed := false
		for _, item := range items {
			if slices.Contains(updated, item) {
				removed = true
				updated = slices.DeleteFunc(updated, func(value string) bool { return value == item })
			}
		}
		if !removed {
			return false
		}
		*list = updated
	default:
		return false
	}
	return true
}

// applySet validates and assigns a complete field value. It is what accepting
// a candidate and the manual profile save both end up doing.
func (p *ProfilePreferences) applySet(field string, raw json.RawMessage) bool {
	if isListField(field) {
		return p.applyListOp(field, OpSet, raw)
	}
	return p.applyScalar(field, raw)
}

// applyOp applies a candidate operation to a copy of the preferences. An
// unknown field or operation, or a value that fails validation, reports false.
func (p ProfilePreferences) applyOp(field, op string, raw json.RawMessage) (ProfilePreferences, bool) {
	if isListField(field) {
		if !p.applyListOp(field, op, raw) {
			return p, false
		}
		return p, true
	}
	if op != OpSet || !p.applyScalar(field, raw) {
		return p, false
	}
	return p, true
}
