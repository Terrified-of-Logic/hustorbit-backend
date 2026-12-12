package server

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/store"
)

const profileQuestionPrefix = "如果你愿意补充画像，"

type profileQuestion struct {
	field string
	text  string
}

func (a *api) profileQuestions(ctx context.Context, userID int64, settings store.AISettings) ([]profileQuestion, error) {
	if !settings.Personalization || !settings.Consent.ShareProfile || !settings.Consent.ExtractProfile {
		return nil, nil
	}
	profile, err := a.store.Profile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && profileOf(profile) == nil {
		return []profileQuestion{{field: "培养归属", text: "可以先到设置填写学院、专业和入学年份，我就能按你的培养归属规划。"}}, nil
	}
	if err != nil {
		return nil, err
	}
	var questions []profileQuestion
	for _, entry := range []struct {
		missing bool
		field   string
		text    string
	}{
		{len(profile.Interests) == 0, "兴趣", "你最近想尝试哪些方向的比赛或项目？"},
		{profile.WeeklyHours == nil, "每周投入", "你通常每周能拿出几个小时做学业规划或备赛？"},
		{profile.WantsPostgraduateRecommendation == nil, "推免意向", "你目前在考虑推免吗？"},
		{profile.TeamPreference == "", "组队偏好", "你更喜欢单人参赛、组队，还是都可以？"},
		{profile.WeightedScoreGoal == nil, "加权目标", "你的百分制加权目标是多少分？"},
		{len(profile.TargetCourses) == 0, "想提升的课程", "这学期你最想提升哪门课？"},
	} {
		if entry.missing {
			questions = append(questions, profileQuestion{field: entry.field, text: profileQuestionPrefix + entry.text})
		}
	}
	return questions, nil
}

func profileQuestionSystem(questions []profileQuestion) string {
	if len(questions) == 0 {
		return aiSystemPrompt
	}
	fields := make([]string, 0, len(questions))
	for _, question := range questions {
		fields = append(fields, question.field)
	}
	return aiSystemPrompt + "\n当前画像中未填的字段是" + strings.Join(fields, "、") +
		"。先回答用户的问题。缺失的信息影响本轮建议，或用户想补全画像时，在末尾用「如果你愿意补充画像，」开头问一个相关的具体问题。" +
		"用户可以跳过。使用本轮刚给出的信息，避免重复提问，并尊重明确不想继续的选择。培养归属需在设置填写，其他偏好可以直接回答。"
}

func addProfileQuestion(answer, prompt string, history []agent.Exchange, questions []profileQuestion) string {
	requested := strings.Contains(prompt, "补全画像") || strings.Contains(prompt, "补充画像")
	if len(questions) == 0 || (len(history) != 0 && !requested) ||
		strings.Contains(answer, profileQuestionPrefix) || strings.HasSuffix(answer, "？") || strings.HasSuffix(answer, "?") ||
		strings.Contains(prompt, "暂不补充") || strings.Contains(prompt, "不想填写") {
		return answer
	}
	index := slices.IndexFunc(questions, func(candidate profileQuestion) bool {
		return !slices.ContainsFunc(history, func(turn agent.Exchange) bool {
			return strings.Contains(turn.Reply, candidate.text)
		})
	})
	if index >= 0 {
		return answer + "\n\n" + questions[index].text
	}
	return answer
}

func lastProfileQuestion(reply string) string {
	_, question, ok := strings.Cut(agent.CleanToolMarkup(reply), profileQuestionPrefix)
	if !ok {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(question, "\n", 2)[0])
	if !strings.HasSuffix(line, "？") && !strings.HasSuffix(line, "?") {
		return ""
	}
	runes := []rune(line)
	if len(runes) > 240 {
		return ""
	}
	return line
}
