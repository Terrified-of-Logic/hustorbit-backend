package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

// The browser sends results of the same rules that power the academic page.
// The model only receives the explicitly authorized fields, through tools.
type aiAcademicContext struct {
	Weighted    *aiWeighted        `json:"weighted,omitempty"`
	Target      *float64           `json:"target,omitempty"`
	PolicyID    string             `json:"policyId,omitempty"`
	PolicyLabel string             `json:"policyLabel,omitempty"`
	Precision   int                `json:"precision"`
	Progress    *aiCreditProgress  `json:"progress,omitempty"`
	Required    *float64           `json:"requiredAverage,omitempty"`
	InProgress  []aiScenarioCourse `json:"inProgress,omitempty"`
}

type aiWeighted struct {
	Score   *float64 `json:"score"`
	Credits float64  `json:"credits"`
	Courses int      `json:"courses"`
}

type aiCreditProgress struct {
	CurriculumID string             `json:"curriculumId"`
	Version      string             `json:"version"`
	Required     float64            `json:"required"`
	Earned       float64            `json:"earned"`
	InProgress   float64            `json:"inProgress"`
	Remaining    float64            `json:"remaining"`
	Categories   []aiCreditCategory `json:"categories"`
}

type aiCreditCategory struct {
	Category   string  `json:"category"`
	Required   float64 `json:"required"`
	Earned     float64 `json:"earned"`
	InProgress float64 `json:"inProgress"`
	Remaining  float64 `json:"remaining"`
}

type aiScenarioCourse struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Term    string  `json:"term,omitempty"`
	Credits float64 `json:"credits"`
}

type aiScenarioScore struct {
	CourseID string   `json:"courseId"`
	Score    *float64 `json:"score"`
}

type aiScenarioInput struct {
	Name   string            `json:"name,omitempty"`
	Scores []aiScenarioScore `json:"scores"`
}

type aiScenarioEntry struct {
	aiScenarioCourse
	Expected float64 `json:"expected"`
}

type aiScenarioDraft struct {
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	PolicyID  string            `json:"policyId,omitempty"`
	Precision int               `json:"precision"`
	Weighted  float64           `json:"weighted"`
	Credits   float64           `json:"credits"`
	Courses   []aiScenarioEntry `json:"courses"`
}

type aiPlanInput struct {
	ID      string `json:"id"`
	TrackID string `json:"trackId,omitempty"`
}

type aiPlanDraft struct {
	CompetitionID string           `json:"competitionId"`
	Name          string           `json:"name"`
	Version       int              `json:"version"`
	WeeklyHours   *float64         `json:"weeklyHours,omitempty"`
	Tasks         []store.PlanTask `json:"tasks"`
}

type aiDrafts struct {
	Scenario *aiScenarioDraft `json:"scenarioDraft,omitempty"`
	Plan     *aiPlanDraft     `json:"planDraft,omitempty"`
}

func (a *api) aiPlanningTools(userID int64, settings store.AISettings, summary *aiAcademicContext, drafts *aiDrafts) []agent.Tool {
	tools := []agent.Tool{aiTool("draft_competition_plan",
		"从已发布赛事的核验节点生成可确认的个人备赛任务。只在用户要求生成备赛计划时调用，不会保存任务。赛道日期有差异时确认 trackId。",
		`{"type":"object","properties":{"id":{"type":"string"},"trackId":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
		func(ctx context.Context, args aiPlanInput) (agent.ToolResult, error) {
			result, draft, err := a.aiPlan(ctx, args, userID, settings.Personalization && settings.Consent.ShareProfile)
			if draft != nil {
				drafts.Plan = draft
			}
			return result, err
		})}
	if summary == nil || !settings.Personalization || !settings.Consent.ShareGrades {
		return tools
	}
	allowed := *summary
	if !settings.Consent.ShareCourses {
		allowed.InProgress, allowed.Required = nil, nil
	}
	if !settings.Consent.ShareProfile {
		allowed.PolicyID, allowed.PolicyLabel, allowed.Target, allowed.Required = "", "", nil, nil
	}
	if !settings.Consent.ShareProfile || !settings.Consent.ShareCourses {
		allowed.Progress = nil
	}

	tools = append(tools, aiPersonalTool("get_academic_summary",
		"读取学业页计算的实际加权、已确认学分、培养方案分类缺口、目标所需均分和可推演课程。仅返回已授权且已加载的摘要；缺失字段不可猜测。",
		func(ctx context.Context) (agent.ToolResult, error) {
			result := agent.ToolResult{Data: allowed}
			if allowed.Progress != nil {
				curriculum, err := a.store.Curriculum(ctx, allowed.Progress.CurriculumID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return agent.ToolResult{}, err
				}
				if curriculum.SourceURL != "" {
					result.Sources = append(result.Sources, agent.Source{Title: "培养方案 " + curriculum.Version, URL: curriculum.SourceURL})
				}
			}
			return result, nil
		}))
	if allowed.Weighted == nil || len(allowed.InProgress) == 0 {
		return tools
	}
	return append(tools, aiTool("calculate_score_scenario",
		"用已确认成绩的加权基线和用户指定的在修课程预期分计算推演。先查 get_academic_summary 获取课程 ID。仅在用户要求生成可保存场景时提供 name，界面会让用户确认。未指定分数的课程不参与，不自行猜测。",
		`{"type":"object","properties":{"name":{"type":"string","maxLength":50},"scores":{"type":"array","minItems":1,"maxItems":12,"items":{"type":"object","properties":{"courseId":{"type":"string"},"score":{"type":"number","minimum":0,"maximum":100}},"required":["courseId","score"],"additionalProperties":false}}},"required":["scores"],"additionalProperties":false}`,
		func(_ context.Context, args aiScenarioInput) (agent.ToolResult, error) {
			draft, ok := allowed.scenario(args)
			if !ok {
				return agent.ToolResult{Status: "invalid_arguments"}, nil
			}
			if draft.Name != "" {
				savable := draft
				savable.ID, savable.PolicyID = rand.Text(), summary.PolicyID
				drafts.Scenario = &savable
			}
			return agent.ToolResult{Data: draft}, nil
		}))
}

func (summary aiAcademicContext) scenario(args aiScenarioInput) (aiScenarioDraft, bool) {
	name := strings.TrimSpace(args.Name)
	if utf8.RuneCountInString(name) > 50 || len(args.Scores) == 0 || len(args.Scores) > 12 {
		return aiScenarioDraft{}, false
	}
	baseline := summary.Weighted
	if baseline == nil || baseline.Credits < 0 || (baseline.Credits > 0 && (baseline.Score == nil || !validScore(*baseline.Score))) {
		return aiScenarioDraft{}, false
	}
	credits, points := baseline.Credits, 0.0
	if baseline.Score != nil {
		points = credits * *baseline.Score
	}
	courses := make(map[string]aiScenarioCourse, len(summary.InProgress))
	for _, course := range summary.InProgress {
		courses[course.ID] = course
	}
	entries := make([]aiScenarioEntry, 0, len(args.Scores))
	for _, item := range args.Scores {
		course, exists := courses[item.CourseID]
		if !exists || course.Credits <= 0 || item.Score == nil || !validScore(*item.Score) {
			return aiScenarioDraft{}, false
		}
		delete(courses, item.CourseID)
		credits += course.Credits
		points += course.Credits * *item.Score
		entries = append(entries, aiScenarioEntry{aiScenarioCourse: course, Expected: *item.Score})
	}
	weighted := points / credits
	if math.IsNaN(weighted) || math.IsInf(weighted, 0) {
		return aiScenarioDraft{}, false
	}
	return aiScenarioDraft{Name: name, Precision: max(0, min(summary.Precision, 10)), Weighted: weighted, Credits: credits, Courses: entries}, true
}

func (a *api) aiPlan(ctx context.Context, input aiPlanInput, userID int64, shareProfile bool) (agent.ToolResult, *aiPlanDraft, error) {
	if !cursorIDPattern.MatchString(input.ID) {
		return agent.ToolResult{Status: "invalid_arguments"}, nil, nil
	}
	record, err := a.store.Competition(ctx, input.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return agent.ToolResult{Status: "not_found"}, nil, nil
	}
	if err != nil {
		return agent.ToolResult{}, nil, err
	}
	if record.Edition.PublicationStatus != "published" {
		return agent.ToolResult{Status: "not_available"}, nil, nil
	}
	now := time.Now()
	today := now.In(beijing).Format(time.DateOnly)
	closed := make(map[string]bool)
	for _, window := range record.Edition.Windows {
		closed[window.ID] = window.Kind != "event" && window.Status(now) == competition.Closed
	}
	official := record.Edition.OfficialNodes()
	datedTracks := make(map[string]bool)
	for _, node := range official {
		if date := officialNodeDate(node); node.TrackID != "" && date != nil && *date >= today && !closed[node.ID] {
			datedTracks[node.TrackID] = true
		}
	}
	trackID := strings.TrimSpace(input.TrackID)
	switch {
	case trackID != "":
		if !slices.ContainsFunc(record.Tracks, func(track competition.Track) bool { return track.ID == trackID }) {
			return agent.ToolResult{Status: "invalid_arguments"}, nil, nil
		}
	case len(datedTracks) > 1:
		return agent.ToolResult{Status: "choose_track", Data: record.Tracks}, nil, nil
	case len(datedTracks) == 1:
		for id := range datedTracks {
			trackID = id
		}
	}

	var hours *float64
	if shareProfile {
		hours, err = a.store.EffectiveWeeklyHours(ctx, userID, now)
		if err != nil {
			return agent.ToolResult{}, nil, err
		}
	}
	draft := aiPlanDraft{CompetitionID: input.ID, Name: record.Name, Version: record.Version, WeeklyHours: hours}
	prefix := "ai-" + rand.Text()
	sources := make([]agent.Source, 0)
	seen := make(map[string]bool)
	for _, node := range official {
		date := officialNodeDate(node)
		if (node.TrackID != "" && node.TrackID != trackID) || date == nil || *date < today || closed[node.ID] || len(draft.Tasks) == 12 {
			continue
		}
		title, daysBefore := planTaskSuggestion(node.Kind)
		if hours != nil && *hours > 0 && *hours < 4 {
			daysBefore += 2
		}
		if node.Label != "" {
			title += "：" + node.Label
		}
		titleRunes := []rune(title)
		title = string(titleRunes[:min(len(titleRunes), 100)])
		due, _ := time.Parse(time.DateOnly, *date)
		taskDate := max(today, due.AddDate(0, 0, -daysBefore).Format(time.DateOnly))
		draft.Tasks = append(draft.Tasks, store.PlanTask{
			ID: prefix + "-" + node.ID, Title: title, DueDate: &taskDate, NodeID: &node.ID,
		})
		if node.SourceURL != "" && !seen[node.SourceURL] {
			sources = append(sources, agent.Source{ID: node.SourceID, Title: node.Label, URL: node.SourceURL})
			seen[node.SourceURL] = true
		}
	}
	if len(draft.Tasks) == 0 {
		return agent.ToolResult{Status: "no_verified_future_nodes"}, nil, nil
	}
	slices.SortStableFunc(draft.Tasks, func(a, b store.PlanTask) int { return strings.Compare(*a.DueDate, *b.DueDate) })
	return agent.ToolResult{Data: draft, Sources: sources}, &draft, nil
}

func planTaskSuggestion(kind string) (string, int) {
	switch kind {
	case "internal_registration":
		return "核对资格并准备报名材料", 3
	case "team_deadline":
		return "确认队友与分工", 3
	case "submission":
		return "检查并完成提交材料", 2
	case "event":
		return "完成赛前演练并确认安排", 2
	default:
		return "核对要求并完成准备", 2
	}
}
