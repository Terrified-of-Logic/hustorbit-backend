package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
)

func aiTool[T any](name, description, schema string, run func(context.Context, T) (agent.ToolResult, error)) agent.Tool {
	return agent.Tool{Name: name, Description: description, Parameters: json.RawMessage(schema),
		Run: func(ctx context.Context, raw string) (agent.ToolResult, error) {
			if len(raw) > 2048 {
				return agent.ToolResult{Status: "invalid_arguments"}, nil
			}
			d := json.NewDecoder(strings.NewReader(raw))
			d.DisallowUnknownFields()
			var args *T
			if err := d.Decode(&args); err != nil || args == nil || d.Decode(new(any)) != io.EOF {
				return agent.ToolResult{Status: "invalid_arguments"}, nil
			}
			return run(ctx, *args)
		}}
}

const noAIArguments = `{"type":"object","properties":{},"additionalProperties":false}`

func aiPersonalTool(name, description string, run func(context.Context) (agent.ToolResult, error)) agent.Tool {
	return aiTool(name, description, noAIArguments, func(ctx context.Context, _ struct{}) (agent.ToolResult, error) {
		return run(ctx)
	})
}

type competitionQuery struct {
	Query *string `json:"query"`
}
type competitionID struct {
	ID string `json:"id"`
}
type recognitionQuery struct {
	ID      string `json:"id"`
	College string `json:"college"`
	Major   string `json:"major,omitempty"`
	Cohort  int    `json:"cohort"`
}

type policyQuery struct {
	College string `json:"college"`
	Cohort  int    `json:"cohort"`
}

func (a *api) aiTools(user store.User, settings store.AISettings) []agent.Tool {
	userID := user.ID
	tools := []agent.Tool{
		aiTool("search_competitions", "按比赛名称、别名或方向查竞赛，可用空字符串浏览部分赛事",
			`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`, a.aiSearchCompetitions),
		aiTool("get_competition", "按赛事届次 ID 查询官方节点和来源",
			`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`, a.aiCompetition),
		aiTool("find_policy_clauses", "按学院全称与毕业届别查已发布推免学业口径及条款",
			`{"type":"object","properties":{"college":{"type":"string"},"cohort":{"type":"integer"}},"required":["college","cohort"],"additionalProperties":false}`, a.aiPolicy),
		aiTool("find_competition_recognition", "按赛事届次、学院、专业和推免届别查竞赛奖励认定，区分本届与历史参考；缺条款时保持待核实。",
			`{"type":"object","properties":{"id":{"type":"string"},"college":{"type":"string"},"major":{"type":"string"},"cohort":{"type":"integer"}},"required":["id","college","cohort"],"additionalProperties":false}`, a.aiRecognition),
	}
	if !settings.Personalization {
		return tools
	}
	tools = append(tools, aiPersonalTool("get_user_info",
		"读取当前账号的昵称、注册时间、角色和冰岩连接状态，并在画像授权时补充学院、专业、入学年份、目标届别、年级、兴趣、目标和每周投入。未获授权的字段不会返回。",
		func(ctx context.Context) (agent.ToolResult, error) {
			return a.aiUserInfo(ctx, user, settings)
		}))
	consent := settings.Consent
	if consent.ShareProfile {
		tools = append(tools, aiPersonalTool("get_profile_summary", "读取当前用户已确认的学业画像摘要", func(ctx context.Context) (agent.ToolResult, error) {
			return a.aiProfile(ctx, userID)
		}))
	}
	if consent.ShareCourses {
		tools = append(tools, aiPersonalTool("get_course_summary", "读取当前用户手动录入或冰岩同步的课程名称、学期和已填学分，适合关联课程资料；未连接冰岩时仍会返回手动课程", func(ctx context.Context) (agent.ToolResult, error) {
			return a.aiCourses(ctx, userID)
		}))
	}
	if consent.ShareGrades {
		tools = append(tools, aiPersonalTool("get_grade_summary", "读取当前用户录入的成绩条数和记录学分合计，汇总未经学院口径筛选", func(ctx context.Context) (agent.ToolResult, error) {
			return a.aiGrades(ctx, userID)
		}))
	}
	if consent.ShareSchedule {
		tools = append(tools, aiPersonalTool("get_schedule_summary", "读取当前用户课表的星期、周次和节次摘要", func(ctx context.Context) (agent.ToolResult, error) {
			return a.aiSchedule(ctx, userID)
		}))
	}
	return tools
}

func (a *api) aiSearchCompetitions(ctx context.Context, args competitionQuery) (agent.ToolResult, error) {
	if args.Query == nil {
		return agent.ToolResult{Status: "invalid_arguments"}, nil
	}
	query := strings.ToLower(strings.TrimSpace(*args.Query))
	now := time.Now()
	editions, err := a.store.Competitions(ctx)
	if err != nil {
		return agent.ToolResult{}, err
	}
	type hit struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Year   int    `json:"year"`
		Status string `json:"status"`
	}
	items := make([]hit, 0, 8)
	for _, record := range editions {
		if !matchesCompetitionKeyword(record.Edition, query) {
			continue
		}
		item, visible := toCompetitionItem(record.Edition, now)
		if !visible {
			continue
		}
		status, _ := record.Registration(now)
		items = append(items, hit{item.ID, item.Name, item.Edition, string(status)})
		if len(items) == cap(items) {
			break
		}
	}
	return agent.ToolResult{Data: items}, nil
}

func (a *api) aiCompetition(ctx context.Context, args competitionID) (agent.ToolResult, error) {
	if !cursorIDPattern.MatchString(args.ID) {
		return agent.ToolResult{Status: "invalid_arguments"}, nil
	}
	record, err := a.store.Competition(ctx, args.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return agent.ToolResult{Status: "not_found"}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	item, visible := toCompetitionItem(record.Edition, time.Now())
	if !visible {
		return agent.ToolResult{Status: "not_found"}, nil
	}
	var sources []agent.Source
	for _, source := range competitionSources(record.Edition) {
		sources = append(sources, agent.Source{ID: source.ID, Title: source.Title, URL: source.URL})
	}
	status, _ := record.Registration(time.Now())
	return agent.ToolResult{Data: struct {
		competitionItem
		Version int               `json:"version"`
		Status  string            `json:"status"`
		Nodes   []competitionNode `json:"nodes"`
	}{item, record.Version, string(status), competitionNodes(record.Edition)}, Sources: sources}, nil
}

func (a *api) aiPolicy(ctx context.Context, args policyQuery) (agent.ToolResult, error) {
	args.College = strings.TrimSpace(args.College)
	if args.College == "" || args.Cohort < 1900 || args.Cohort > 9999 {
		return agent.ToolResult{Status: "invalid_arguments"}, nil
	}
	policies, err := a.store.Policies(ctx, args.College, args.Cohort)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var sources []agent.Source
	verified := policies[:0]
	for _, policy := range policies {
		if policy.Status != "published" {
			continue
		}
		verified = append(verified, policy)
		for _, clause := range policy.Clauses {
			sources = append(sources, agent.Source{Title: policy.College + "学业口径", URL: clause.SourceURL})
		}
	}
	if len(verified) == 0 {
		return agent.ToolResult{Status: "unverified"}, nil
	}
	return agent.ToolResult{Data: verified, Sources: sources}, nil
}

func (a *api) aiRecognition(ctx context.Context, args recognitionQuery) (agent.ToolResult, error) {
	scope := recognitionScope{college: strings.TrimSpace(args.College), major: strings.TrimSpace(args.Major), cohort: args.Cohort}
	if !cursorIDPattern.MatchString(args.ID) || scope.college == "" || scope.cohort < 1900 || scope.cohort > 9999 {
		return agent.ToolResult{Status: "invalid_arguments"}, nil
	}
	record, err := a.store.Competition(ctx, args.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return agent.ToolResult{Status: "not_found"}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	scope.policy, err = a.store.ApplicablePolicy(ctx, scope.college, scope.cohort)
	if err != nil {
		return agent.ToolResult{}, err
	}
	rules := recognitionItems(record.Edition, scope, true)
	result := agent.ToolResult{Status: "unverified", Data: rules}
	for _, rule := range rules {
		if !rule.Historical && rule.Status != "unverified" {
			result.Status = "found"
		}
		if rule.Clause.SourceURL != "" {
			result.Sources = append(result.Sources, agent.Source{Title: rule.Clause.Section, URL: rule.Clause.SourceURL})
		}
	}
	return result, nil
}

func (a *api) aiUserInfo(ctx context.Context, user store.User, settings store.AISettings) (agent.ToolResult, error) {
	info := map[string]any{
		"nickname":          user.Username,
		"createdAt":         user.CreatedAt.In(beijing).Format(time.RFC3339),
		"roles":             accountRoles(user.Role),
		"profileAuthorized": settings.Consent.ShareProfile,
	}
	binding, err := a.store.BingyanBinding(ctx, user.ID)
	if err != nil {
		return agent.ToolResult{}, err
	}
	info["bingyanConnected"] = binding.Status == "connected"
	if !settings.Consent.ShareProfile {
		return agent.ToolResult{Data: info}, nil
	}
	profile, err := a.store.Profile(ctx, user.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return agent.ToolResult{Data: info}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	value := profileOf(profile)
	if value == nil {
		return agent.ToolResult{Data: info}, nil
	}
	hours, err := a.store.EffectiveWeeklyHours(ctx, user.ID, time.Now())
	if err != nil {
		return agent.ToolResult{}, err
	}
	info["profile"] = map[string]any{
		"college": value.College, "major": value.Major, "enrollmentYear": value.EnrollmentYear,
		"targetCohort": value.TargetCohort, "grade": value.Grade, "interests": value.Interests,
		"target": value.Target, "weeklyHours": hours,
	}
	return agent.ToolResult{Data: info}, nil
}

func (a *api) aiProfile(ctx context.Context, userID int64) (agent.ToolResult, error) {
	profile, err := a.store.Profile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return agent.ToolResult{Status: "not_found"}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	value := profileOf(profile)
	if value == nil {
		return agent.ToolResult{Status: "not_found"}, nil
	}
	hours, err := a.store.EffectiveWeeklyHours(ctx, userID, time.Now())
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Data: map[string]any{
		"college": value.College, "major": value.Major, "enrollmentYear": value.EnrollmentYear,
		"targetCohort": value.TargetCohort, "grade": value.Grade, "interests": value.Interests,
		"target": value.Target, "weeklyHours": hours,
	}}, nil
}

func (a *api) aiGrades(ctx context.Context, userID int64) (agent.ToolResult, error) {
	grades, err := a.store.Grades(ctx, userID)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var credits float64
	for _, grade := range grades {
		credits += grade.Credits
	}
	return agent.ToolResult{Data: map[string]any{"recordCount": len(grades), "recordedCredits": credits}}, nil
}

func (a *api) aiCourses(ctx context.Context, userID int64) (agent.ToolResult, error) {
	binding, err := a.store.BingyanBinding(ctx, userID)
	if err != nil {
		return agent.ToolResult{}, err
	}
	manual, err := a.store.ManualCourses(ctx, userID)
	if err != nil {
		return agent.ToolResult{}, err
	}
	connected := binding.Status == "connected"
	total := len(manual)
	items := make([]map[string]any, 0, 20)
	for _, course := range manual {
		if len(items) == 20 {
			break
		}
		items = append(items, map[string]any{"name": course.Name, "term": course.Term, "credits": course.Credits, "source": "manual"})
	}
	if connected {
		courses, err := a.store.BingyanCourses(ctx, binding)
		if err != nil {
			return agent.ToolResult{}, err
		}
		total += len(courses)
		for _, course := range courses {
			if len(items) == 20 {
				break
			}
			items = append(items, map[string]any{"name": course.Name, "term": course.Term, "source": "bingyan"})
		}
	}
	return agent.ToolResult{Data: map[string]any{
		"courses": items, "total": total, "bingyanConnected": connected, "manualCount": len(manual),
	}}, nil
}

func (a *api) aiSchedule(ctx context.Context, userID int64) (agent.ToolResult, error) {
	binding, err := a.store.BingyanBinding(ctx, userID)
	if err != nil || binding.Status != "connected" {
		return agent.ToolResult{Status: "not_connected"}, err
	}
	result, err := a.bingyan.Fetch(ctx, binding, bingyan.Terms, "", "")
	if err != nil {
		return agent.ToolResult{}, err
	}
	terms, err := decodeBingyan[struct{ Terms []bingyan.Term }](result)
	if err != nil {
		return agent.ToolResult{}, err
	}
	for _, term := range terms.Terms {
		if term.Current {
			return a.aiScheduleTerm(ctx, binding, term)
		}
	}
	return agent.ToolResult{Status: "not_found"}, nil
}

func (a *api) aiScheduleTerm(ctx context.Context, binding store.BingyanBinding, term bingyan.Term) (agent.ToolResult, error) {
	response, err := a.bingyan.Fetch(ctx, binding, bingyan.TermDetail, term.ID, "")
	if err != nil {
		return agent.ToolResult{}, err
	}
	timetable, err := decodeBingyan[bingyan.Timetable](response)
	if err != nil || timetable.ID != term.ID {
		return agent.ToolResult{Status: "data_unavailable"}, err
	}
	items := make([]map[string]any, 0, 30)
	truncated := false
	for _, course := range timetable.Courses {
		for _, row := range scheduleItem(course, term.ID).Lessons {
			if len(items) == 30 {
				truncated = true
				break
			}
			items = append(items, map[string]any{"weekday": row.Weekday, "weeks": row.Weeks,
				"startPeriod": row.StartPeriod, "endPeriod": row.EndPeriod})
		}
		if truncated {
			break
		}
	}
	return agent.ToolResult{Data: map[string]any{"term": term.Name, "lessons": items, "truncated": truncated,
		"stale": response.Notice != nil}}, nil
}
