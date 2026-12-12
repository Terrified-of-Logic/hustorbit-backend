// Package recommend scores competitions against one student profile. Home cards
// and the competition list both rank through it, so the rules exist once.
package recommend

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"hustorbit-backend/internal/textmatch"
)

const (
	// comfortableWeeklyHours is the weekly effort the catalog's prep weeks assume.
	comfortableWeeklyHours = 6.0
	recognitionListed      = "listed"
	recognitionApplicable  = "applicable"
	recognitionExcluded    = "excluded"
	recognitionReference   = "reference"

	teamIndividual = "individual"
	teamTeam       = "team"
	teamEither     = "either"
)

// aliasGroups fold synonyms onto the first label, so HPC、超算 and 高性能计算
// count as one interest.
var aliasGroups = [...][]string{
	{"超算", "HPC", "高性能计算", "超级计算", "高性能计算集群"},
	{"数模", "数学建模"},
}

var aliases = func() map[string]string {
	folded := make(map[string]string)
	for _, group := range aliasGroups {
		for _, label := range group {
			folded[textmatch.Normalize(label)] = group[0]
		}
	}
	return folded
}()

// Student is the profile input the ranking reads. Empty fields are unknown.
type Student struct {
	Major               string
	Background          Background
	major               subject
	interests           []subject
	Grade               string
	Interests           []string
	WeeklyHours         *float64
	TeamPreference      string
	WantsRecommendation *bool
}

// Competition is the catalog input the ranking reads.
type Competition struct {
	Title, Description string
	Topics             []string
	EligibleGrades     []string
	// TeamMode is individual, team, either, or empty when unverified.
	TeamMode string
	// PrepWeeks is the suggested preparation time; nil when unverified.
	PrepWeeks *int
	// DaysToDeadline counts calendar days until registration closes; nil when unannounced.
	DaysToDeadline *int
	// Recognition is listed, applicable, reference, excluded, or empty when unverified.
	Recognition string
}

// Result is one scored competition. An ineligible competition is only returned
// so a browsing list can flag it; recommendations drop it.
type Result struct {
	Eligible bool
	// Fit is the 0–100 suitability score.
	Fit int
	// Coverage is the sum of observed weights, not a probability.
	Coverage int
	// Reason is one plain sentence: what matches, then what works against it.
	Reason string
	// Unknowns lists missing competition facts.
	Unknowns []string
}

// component is one scored dimension of the fit.
type component struct {
	known bool
	id    componentKind
	score float64
	// matches and caveats are sentence fragments; caveats read after 「但」.
	matches []string
	caveats []string
	unverif []string
}

// Topic returns the canonical label for a competition topic or a student interest.
func Topic(label string) string {
	if canonical, ok := aliases[textmatch.Normalize(label)]; ok {
		return canonical
	}
	return strings.TrimSpace(label)
}

// Similarity matches normalized topics and explicit synonyms.
func Similarity(left, right string) float64 {
	key := textmatch.Normalize(Topic(left))
	if key != "" && key == textmatch.Normalize(Topic(right)) {
		return 1
	}
	return 0
}

// TeamPreference folds a free-text preference onto individual, team, either,
// or empty when the text names no preference.
func TeamPreference(value string) string {
	normalized := textmatch.Normalize(value)
	switch {
	case normalized == "":
		return ""
	case containsAny(normalized, "都可以", "都行", "皆可", "个人或组队", "either", "both"):
		return teamEither
	case containsAny(normalized, "单人", "个人", "一个人", "solo", "individual"):
		return teamIndividual
	case containsAny(normalized, "组队", "团队", "小组", "team"):
		return teamTeam
	}
	return ""
}

// Rank scores one competition for one student. Only an official eligibility
// mismatch makes a competition ineligible; unverified data is reported as
// unknown and excluded from the weighted sum.
func Rank(student Student, competition Competition) Result {
	if len(competition.EligibleGrades) > 0 && student.Grade != "" &&
		!slices.Contains(competition.EligibleGrades, student.Grade) {
		return Result{Eligible: false, Reason: fmt.Sprintf("仅限%s参加，你目前不符合条件",
			strings.Join(competition.EligibleGrades, "、")), Unknowns: []string{}}
	}
	parts := append(directionComponents(student, competition),
		recognitionComponent(student, competition), teamComponent(student, competition), timeComponent(student, competition))
	result := Result{Eligible: true, Unknowns: []string{}}
	if len(competition.EligibleGrades) == 0 {
		result.Unknowns = append(result.Unknowns, "年级资格待核实")
	}
	matches, caveats := []string{}, []string{}
	for _, part := range parts {
		matches = append(matches, part.matches...)
		caveats = append(caveats, part.caveats...)
		result.Unknowns = append(result.Unknowns, part.unverif...)
	}
	// Normalize over observed dimensions only. A small prior keeps a single
	// weak signal (e.g. team mode alone) from producing 0 or 100.
	weights := [...]int{25, 20, 20, 15, 10, 10}
	if intent := student.WantsRecommendation; intent == nil {
		weights[kindInterest], weights[kindRecognition] = 30, 10
	} else if !*intent {
		weights = [...]int{30, 25, 20, 0, 15, 10}
	}
	weighted := 0.
	for _, p := range parts {
		if p.known {
			w := weights[p.id]
			result.Coverage += w
			weighted += p.score * float64(w)
		}
	}
	const prior = 15
	result.Fit = int(math.Round(100 * (weighted + prior*.5) / (float64(result.Coverage) + prior)))
	result.Reason = sentence(matches, caveats)
	return result
}

type componentKind int

const (
	kindInterest componentKind = iota
	kindMajor
	kindBackground
	kindRecognition
	kindTeam
	kindTime
)

func recognitionComponent(student Student, competition Competition) component {
	part := component{id: kindRecognition}
	if student.WantsRecommendation != nil && !*student.WantsRecommendation {
		return part
	}
	switch competition.Recognition {
	case recognitionListed, recognitionApplicable:
		part.known = true
		part.score = 1
		part.matches = append(part.matches, "本院推免细则列明，获奖后按条件认定")
	case recognitionReference:
		part.known, part.score = true, .65
		part.matches = append(part.matches, "本院往届加分细则列明，可作参考")
	case recognitionExcluded:
		part.known = true
		part.score = 0
		part.caveats = append(part.caveats, "本院推免细则明确排除该赛事")
	}
	return part
}

func teamComponent(student Student, competition Competition) component {
	part := component{id: kindTeam}
	mode := competition.TeamMode
	if mode != teamIndividual && mode != teamTeam && mode != teamEither {
		part.unverif = append(part.unverif, "组队方式待核实")
		return part
	}
	preference := TeamPreference(student.TeamPreference)
	if preference == "" {
		return part
	}
	part.known = true
	switch {
	case mode == teamEither:
		part.score = 1
		part.matches = append(part.matches, "个人或组队都可以")
	case preference == teamEither, preference == mode:
		part.score = 1
		if mode == teamTeam {
			part.matches = append(part.matches, "需要组队，符合你的偏好")
		} else {
			part.matches = append(part.matches, "个人参赛，符合你的偏好")
		}
	case preference == teamIndividual:
		part.score = 0
		part.caveats = append(part.caveats, "你偏好单人，这场需要组队")
	default:
		part.score = 0
		part.caveats = append(part.caveats, "你偏好组队，这场只能个人参赛")
	}
	return part
}

func timeComponent(student Student, competition Competition) component {
	part := component{id: kindTime}
	scores := []float64{}
	if competition.PrepWeeks != nil && *competition.PrepWeeks > 0 && competition.DaysToDeadline != nil {
		days, weeks := max(*competition.DaysToDeadline, 0), *competition.PrepWeeks
		scores = append(scores, min(1, float64(days)/float64(weeks*7)))
		if days < weeks*7 {
			part.caveats = append(part.caveats, fmt.Sprintf("距报名截止仅剩 %d 天，建议备赛 %d 周，时间偏紧", days, weeks))
		} else {
			part.matches = append(part.matches, fmt.Sprintf("距报名截止还有 %d 天，建议备赛 %d 周", days, weeks))
		}
	}
	if student.WeeklyHours != nil {
		hours := *student.WeeklyHours
		scores = append(scores, max(0, min(1, hours/comfortableWeeklyHours)))
		if hours < comfortableWeeklyHours {
			part.caveats = append(part.caveats, fmt.Sprintf("你每周可投入 %s 小时，备赛时间偏紧", formatHours(hours)))
		}
	}
	if len(scores) > 0 {
		part.known = true
		total := 0.0
		for _, score := range scores {
			total += score
		}
		part.score = total / float64(len(scores))
	}
	return part
}

// sentence reads the fragments as one line: matches first, then the caveats
// after a single 「但」. With nothing to say it returns an empty string, because
// the ranking does not know whether registration is open.
func sentence(matches, caveats []string) string {
	if len(matches) == 0 && len(caveats) == 0 {
		return ""
	}
	text := strings.Join(matches, "，")
	if len(caveats) == 0 {
		return text
	}
	if text != "" {
		text += "，但"
	}
	return text + strings.Join(caveats, "，")
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, textmatch.Normalize(needle)) {
			return true
		}
	}
	return false
}

func formatHours(hours float64) string {
	if hours == float64(int(hours)) {
		return fmt.Sprintf("%d", int(hours))
	}
	return fmt.Sprintf("%.1f", hours)
}
