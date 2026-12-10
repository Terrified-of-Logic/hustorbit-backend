// Package recommend scores competitions against one student profile. Home cards
// and the competition list both rank through it, so the rules exist once.
package recommend

import (
	"fmt"
	"slices"
	"strings"

	"hustorbit-backend/internal/textmatch"
)

const (
	minSimilarity         = 0.6
	containmentSimilarity = 0.9
	minRunes              = 2
	maxRunes              = 64
	// comfortableWeeklyHours is the weekly effort the catalog's prep weeks assume.
	comfortableWeeklyHours = 6.0
	// unknownScore keeps an unverified or unfilled component from tilting the fit either way.
	unknownScore = 0.5

	recognitionListed     = "listed"
	recognitionApplicable = "applicable"
	recognitionExcluded   = "excluded"

	teamIndividual = "individual"
	teamTeam       = "team"
	teamEither     = "either"
)

// aliasGroups fold synonyms onto the first label, so HPC、超算 and 高性能计算
// count as one interest.
var aliasGroups = [...][]string{
	{"超算", "HPC", "高性能计算", "超级计算", "高性能计算集群"},
	{"数模", "数学建模", "建模"},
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
	Grade               string
	Interests           []string
	WeeklyHours         *float64
	TeamPreference      string
	WantsRecommendation *bool
}

// Competition is the catalog input the ranking reads.
type Competition struct {
	Topics         []string
	EligibleGrades []string
	// TeamMode is individual, team, either, or empty when unverified.
	TeamMode string
	// PrepWeeks is the suggested preparation time; nil when unverified.
	PrepWeeks *int
	// DaysToDeadline counts calendar days until registration closes; nil when unannounced.
	DaysToDeadline *int
	// Recognition is listed, applicable, excluded, or empty when unverified.
	Recognition string
}

// Result is one scored competition. An ineligible competition is only returned
// so a browsing list can flag it; recommendations drop it.
type Result struct {
	Eligible bool
	// Fit is the 0–100 suitability score.
	Fit int
	// Reason is one plain sentence: what matches, then what works against it.
	Reason string
	// Unknowns lists what could not be verified from the catalog or the profile.
	Unknowns []string
}

// component is one scored dimension of the fit.
type component struct {
	id    componentKind
	score float64
	// matches and caveats are sentence fragments; caveats read after 「但」.
	matches []string
	caveats []string
	missing []string
	unverif []string
}

// Topic returns the canonical label for a competition topic or a student interest.
func Topic(label string) string {
	if canonical, ok := aliases[textmatch.Normalize(label)]; ok {
		return canonical
	}
	return strings.TrimSpace(label)
}

// Similarity scores two labels from 0 to 1: canonical equality, containment,
// then the longest common subsequence. Labels of one rune or beyond maxRunes
// only match exactly, so a stray character or a pasted paragraph is not an interest.
func Similarity(left, right string) float64 {
	canonicalLeft, canonicalRight := Topic(left), Topic(right)
	if canonicalLeft != "" && canonicalLeft == canonicalRight {
		return 1
	}
	a, b := []rune(textmatch.Normalize(left)), []rune(textmatch.Normalize(right))
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if slices.Equal(a, b) {
		return 1
	}
	if len(a) < minRunes || len(b) < minRunes || len(a) > maxRunes || len(b) > maxRunes {
		return 0
	}
	if strings.Contains(string(a), string(b)) || strings.Contains(string(b), string(a)) {
		return containmentSimilarity
	}
	if dice := textmatch.Dice(a, b); dice >= minSimilarity {
		return dice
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
// unknown and scored neutrally.
func Rank(student Student, competition Competition) Result {
	if len(competition.EligibleGrades) > 0 && student.Grade != "" &&
		!slices.Contains(competition.EligibleGrades, student.Grade) {
		return Result{Eligible: false, Reason: fmt.Sprintf("仅限%s参加，你目前不符合条件",
			strings.Join(competition.EligibleGrades, "、")), Unknowns: []string{}}
	}
	parts := []component{
		interestComponent(student, competition),
		recognitionComponent(student, competition),
		teamComponent(student, competition),
		timeComponent(student, competition),
	}
	result := Result{Eligible: true, Unknowns: []string{}}
	if len(competition.EligibleGrades) == 0 {
		result.Unknowns = append(result.Unknowns, "年级资格待核实")
	}
	matches, caveats := []string{}, []string{}
	for _, part := range parts {
		matches = append(matches, part.matches...)
		caveats = append(caveats, part.caveats...)
		for _, field := range part.missing {
			result.Unknowns = append(result.Unknowns, "画像未填写："+field)
		}
		result.Unknowns = append(result.Unknowns, part.unverif...)
	}
	fit := 0.0
	for _, part := range parts {
		fit += part.score * weight(part.id, student.WantsRecommendation)
	}
	result.Fit = int(fit*100 + 0.5)
	result.Reason = sentence(matches, caveats)
	return result
}

// weight returns the share of the fit one component carries. The recognition
// share follows the student's recommendation intent; what it gives up goes to
// interest when the student wants recommendation and to team fit when not.
func weight(kind componentKind, intent *bool) float64 {
	interest, recognition, team := 0.45, 0.20, 0.10
	switch {
	case intent == nil:
	case *intent:
		interest, recognition = 0.40, 0.35
	default:
		recognition, team = 0.05, 0.15
	}
	switch kind {
	case kindInterest:
		return interest
	case kindRecognition:
		return recognition
	case kindTeam:
		return team
	default:
		return 1 - interest - recognition - team
	}
}

type componentKind int

const (
	kindInterest componentKind = iota
	kindRecognition
	kindTeam
	kindTime
)

func interestComponent(student Student, competition Competition) component {
	part := component{id: kindInterest, score: unknownScore}
	if len(competition.Topics) == 0 {
		part.unverif = append(part.unverif, "比赛方向待核实")
	}
	if len(student.Interests) == 0 {
		part.missing = append(part.missing, "兴趣")
		return part
	}
	best, matched := 0.0, map[string]bool{}
	for _, interest := range student.Interests {
		for _, topic := range competition.Topics {
			similarity := Similarity(interest, topic)
			if similarity < minSimilarity {
				continue
			}
			best = max(best, similarity)
			canonical := Topic(topic)
			if matched[canonical] {
				continue
			}
			matched[canonical] = true
			if similarity == 1 {
				part.matches = append(part.matches, "匹配"+canonical+"兴趣")
			} else {
				part.matches = append(part.matches, fmt.Sprintf("兴趣「%s」与「%s」相近", strings.TrimSpace(interest), canonical))
			}
		}
	}
	if len(competition.Topics) > 0 {
		part.score = best
	}
	return part
}

func recognitionComponent(student Student, competition Competition) component {
	part := component{id: kindRecognition, score: unknownScore}
	if student.WantsRecommendation == nil {
		part.missing = append(part.missing, "推免意向")
	}
	switch competition.Recognition {
	case recognitionListed, recognitionApplicable:
		part.score = 1
		switch {
		case student.WantsRecommendation == nil:
			part.matches = append(part.matches, "本院推免细则列明")
		case *student.WantsRecommendation:
			part.matches = append(part.matches, "本院推免细则列明，计入推免认定")
		default:
			part.matches = append(part.matches, "本院推免细则列明")
			part.caveats = append(part.caveats, "你暂不考虑推免")
		}
	case recognitionExcluded:
		part.score = 0
		part.caveats = append(part.caveats, "本院推免细则明确排除该赛事")
	default:
		part.unverif = append(part.unverif, "本院推免认定待核实")
	}
	return part
}

func teamComponent(student Student, competition Competition) component {
	part := component{id: kindTeam, score: unknownScore}
	mode := competition.TeamMode
	if mode != teamIndividual && mode != teamTeam && mode != teamEither {
		part.unverif = append(part.unverif, "组队方式待核实")
		return part
	}
	preference := TeamPreference(student.TeamPreference)
	if preference == "" {
		part.missing = append(part.missing, "组队偏好")
		return part
	}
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
	part := component{id: kindTime, score: unknownScore}
	scores := []float64{}
	if competition.PrepWeeks == nil || *competition.PrepWeeks <= 0 {
		part.unverif = append(part.unverif, "建议备赛时长待核实")
	} else if competition.DaysToDeadline != nil {
		days, weeks := max(*competition.DaysToDeadline, 0), *competition.PrepWeeks
		scores = append(scores, min(1, float64(days)/float64(weeks*7)))
		if days < weeks*7 {
			part.caveats = append(part.caveats, fmt.Sprintf("距报名截止仅剩 %d 天，建议备赛 %d 周，时间偏紧", days, weeks))
		} else {
			part.matches = append(part.matches, fmt.Sprintf("距报名截止还有 %d 天，建议备赛 %d 周", days, weeks))
		}
	}
	if student.WeeklyHours == nil {
		part.missing = append(part.missing, "每周投入")
	} else {
		hours := *student.WeeklyHours
		scores = append(scores, min(1, hours/comfortableWeeklyHours))
		if hours < comfortableWeeklyHours {
			part.caveats = append(part.caveats, fmt.Sprintf("你每周可投入 %s 小时，备赛时间偏紧", formatHours(hours)))
		}
	}
	if len(scores) > 0 {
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
