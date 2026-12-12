package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/agent"
	"hustorbit-backend/internal/store"
)

var errExtractionCanceled = errors.New("profile extraction canceled")

// RunProfileExtraction runs one worker until the server context is canceled.
func (s *Server) RunProfileExtraction(ctx context.Context) {
	a := s.api
	if a.agent == nil {
		return
	}
	for ctx.Err() == nil {
		processed, err := a.processExtraction(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.logger.Error("profile extraction queue operation failed")
		}
		if processed && err == nil {
			continue
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (a *api) processExtraction(ctx context.Context) (bool, error) {
	job, err := a.store.ClaimProfileExtraction(ctx, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	history, err := a.store.ProfileExtractionHistory(ctx, job, 64)
	if err != nil {
		return true, a.store.FailProfileExtraction(ctx, job, true, time.Now())
	}
	const maxContextRunes = 36_000
	contextTurns := make([]agent.Exchange, 0, len(history))
	contextRunes := 0
	for i := len(history) - 1; i >= 0; i-- {
		turn := history[i]
		reply := agent.CleanToolMarkup(turn.Reply)
		contextRunes += utf8.RuneCountInString(turn.Question) + utf8.RuneCountInString(reply)
		if contextRunes > maxContextRunes {
			break
		}
		contextTurns = append(contextTurns, agent.Exchange{Question: turn.Question, Reply: reply})
	}
	slices.Reverse(contextTurns)
	fields, clarifications, err := a.agent.ExtractProfile(ctx, job.ID, job.Message, contextTurns, func(ctx context.Context) error {
		active, err := a.store.ProfileExtractionActive(ctx, job)
		if err == nil && !active {
			return errExtractionCanceled
		}
		return err
	})
	if errors.Is(err, errExtractionCanceled) || ctx.Err() != nil {
		return true, nil
	}
	if err != nil {
		if !errors.Is(err, agent.ErrBusy) {
			a.logger.Warn("profile extraction model call failed", "attempt", job.Attempt)
		}
		return true, a.store.FailProfileExtraction(ctx, job, !errors.Is(err, agent.ErrRejected), time.Now())
	}
	items := make([]store.ExtractedPreference, 0, len(fields))
	for _, field := range fields {
		items = append(items, store.ExtractedPreference{Field: field.Field, Op: field.Op, Scope: field.Scope, Delta: field.Value})
	}
	questions := make([]store.ExtractedClarification, 0, len(clarifications))
	for _, clarification := range clarifications {
		questions = append(questions, store.ExtractedClarification{Question: clarification.Question, Fields: clarification.Fields})
	}
	return true, a.store.FinishProfileExtraction(ctx, job, items, questions)
}

func (a *api) deleteAIChat(c *gin.Context) {
	id := c.Param("sessionId")
	if !aiSessionID.MatchString(id) {
		validationError(c, "sessionId", "会话标识不合法")
		return
	}
	if err := a.store.DeleteAIChatSession(c.Request.Context(), currentUser(c).ID, id); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) listProfileCandidates(c *gin.Context) {
	ctx, userID := c.Request.Context(), currentUser(c).ID
	items, err := a.store.ProfileCandidates(ctx, userID)
	if err != nil {
		a.fail(c, err)
		return
	}
	for i := range items {
		items[i].CreatedAt = items[i].CreatedAt.In(beijing)
	}
	clarifications, err := a.store.ProfileClarifications(ctx, userID)
	if err != nil {
		a.fail(c, err)
		return
	}
	for i := range clarifications {
		clarifications[i].CreatedAt = clarifications[i].CreatedAt.In(beijing)
	}
	hours, err := a.store.EffectiveWeeklyHours(ctx, userID, time.Now())
	if err != nil {
		a.fail(c, err)
		return
	}
	result := gin.H{"items": items, "clarifications": clarifications, "weeklyHours": hours}
	if raw := c.Query("afterVersion"); raw != "" {
		version, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || version < 0 {
			validationError(c, "afterVersion", "画像版本须为非负整数")
			return
		}
		profile, err := a.store.ProfileAfter(ctx, userID, version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			a.fail(c, err)
			return
		}
		if err == nil {
			result["profile"] = profileOf(profile)
		}
	}
	c.JSON(http.StatusOK, result)
}

func (a *api) dismissProfileClarification(c *gin.Context) {
	err := a.store.DismissProfileClarification(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if a.academicError(c, err, "澄清问题不存在") {
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) acceptProfileCandidate(c *gin.Context) {
	profile, err := a.store.AcceptProfileCandidate(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	switch {
	case err == nil:
		c.JSON(http.StatusOK, profileOf(profile))
	case errors.Is(err, sql.ErrNoRows):
		respondError(c, http.StatusNotFound, "NOT_FOUND", "画像候选不存在")
	case errors.Is(err, store.ErrCandidateConflict):
		respondError(c, http.StatusConflict, "PROFILE_CANDIDATE_CONFLICT", "该字段已被修改，请核对当前画像")
	case errors.Is(err, store.ErrProfileRequired):
		respondError(c, http.StatusConflict, "PROFILE_REQUIRED", "请先填写基础画像")
	default:
		a.fail(c, err)
	}
}

func (a *api) rejectProfileCandidate(c *gin.Context) {
	err := a.store.RejectProfileCandidate(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if a.academicError(c, err, "画像候选不存在") {
		return
	}
	c.Status(http.StatusNoContent)
}
