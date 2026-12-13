package agent

import (
	"context"
	"strings"
	"unicode/utf8"
)

const titlePrompt = `你是学习规划助手的标题生成器。根据用户的一句提问，给出一个 6 到 16 个字的中文短标题。只输出标题本身：不要引号、不要书名号、不要标点结尾，不要说「标题」两个字，不要解释。`

// Title 用一条提问生成会话标题；失败时调用方回退到原问题。
func (s *Service) Title(ctx context.Context, jobID, question string) (string, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return "", ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	reply, err := s.complete(ctx, "title-"+jobID,
		[]message{{Role: "system", Content: titlePrompt}, {Role: "user", Content: question}}, nil, completionOptions{})
	if err != nil {
		return "", err
	}
	title := strings.Trim(strings.TrimSpace(reply.Content), "\"'「」《》“”‘’。，,：: \n\t")
	if utf8.RuneCountInString(title) > 20 {
		title = string([]rune(title)[:20])
	}
	if strings.TrimSpace(title) == "" {
		return "", ErrUpstream
	}
	return title, nil
}
