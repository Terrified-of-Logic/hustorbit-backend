package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

type planNode struct {
	competitionNode
	ID      string `json:"id"`
	Changed bool   `json:"changed"`
}

type planAssumptions struct {
	WeeklyHours      *float64 `json:"weeklyHours,omitempty"`
	UnannouncedNodes []string `json:"unannouncedNodes"`
}

type planResponse struct {
	CompetitionID string           `json:"competitionId"`
	OfficialNodes []planNode       `json:"officialNodes"`
	Tasks         []store.PlanTask `json:"tasks"`
	Assumptions   planAssumptions  `json:"assumptions"`
	UpdatedAt     time.Time        `json:"updatedAt"`
}

type planTaskInput struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	DueDate    *string `json:"dueDate"`
	Done       *bool   `json:"done"`
	AffectedBy *string `json:"affectedBy"`
}

func (a *api) getPlan(c *gin.Context) {
	id := c.Param("competitionId")
	plan, err := a.store.Plan(c.Request.Context(), currentUser(c).ID, id)
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "赛事不存在")
		return
	}
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, presentPlan(plan))
}

func (a *api) savePlanTasks(c *gin.Context) {
	var input struct {
		Tasks     *[]planTaskInput `json:"tasks"`
		Version   int              `json:"version,omitempty"`
		UpdatedAt *time.Time       `json:"updatedAt,omitempty"`
	}
	if !readJSON(c, &input) {
		return
	}
	if input.Tasks == nil {
		validationError(c, "tasks", "请提供任务数组")
		return
	}

	options := store.PlanWriteOptions{IfUpdatedAt: input.UpdatedAt}
	if c.Request.Method == http.MethodPost {
		if input.Version < 1 || len(*input.Tasks) == 0 || len(*input.Tasks) > 12 {
			validationError(c, "tasks", "请提供赛事版本和 1–12 条待追加任务")
			return
		}
		options.AppendVersion = input.Version
	}
	tasks := make([]store.PlanTask, 0, len(*input.Tasks))
	seen := make(map[string]bool, len(*input.Tasks))
	for i, item := range *input.Tasks {
		if field, message := item.validate(seen); field != "" {
			validationError(c, fmt.Sprintf("tasks[%d].%s", i, field), message)
			return
		}
		seen[item.ID] = true
		tasks = append(tasks, store.PlanTask{
			ID: item.ID, Title: strings.TrimSpace(item.Title), DueDate: item.DueDate,
			Done: *item.Done, NodeID: item.AffectedBy,
		})
	}

	plan, err := a.store.SavePlanTasks(c.Request.Context(), currentUser(c).ID, c.Param("competitionId"), tasks, options)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		validationError(c, "competitionId", "赛事不存在")
	case errors.Is(err, store.ErrPlanChanged):
		respondError(c, http.StatusConflict, "PLAN_CHANGED", "赛事或备赛计划已更新，请重新核对")
	case errors.Is(err, store.ErrPlanNode):
		validationError(c, "tasks", "受影响节点需属于当前赛事")
	case err != nil:
		a.fail(c, err)
	default:
		c.JSON(http.StatusOK, presentPlan(plan))
	}
}

func (task planTaskInput) validate(seen map[string]bool) (field, message string) {
	switch {
	case strings.TrimSpace(task.ID) == "" || seen[task.ID]:
		return "id", "任务 ID 必填且不可重复"
	case strings.TrimSpace(task.Title) == "" || utf8.RuneCountInString(task.Title) > 100:
		return "title", "任务标题须为 1–100 个字符"
	case task.Done == nil:
		return "done", "请提供任务完成状态"
	}
	if task.DueDate != nil {
		if _, err := time.Parse(time.DateOnly, *task.DueDate); err != nil {
			return "dueDate", "日期须使用 YYYY-MM-DD 格式"
		}
	}
	return "", ""
}

func (a *api) acknowledgePlan(c *gin.Context) {
	if err := a.store.AcknowledgePlan(c.Request.Context(), currentUser(c).ID, c.Param("competitionId")); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func presentPlan(plan store.CompetitionPlan) planResponse {
	nodes, changed, unannounced := planNodes(plan.Current, plan.Baseline)
	tasks := make([]store.PlanTask, 0, len(plan.Tasks))
	for _, task := range plan.Tasks {
		if task.NodeID != nil && !changed[*task.NodeID] {
			task.NodeID = nil
		}
		tasks = append(tasks, task)
	}
	return planResponse{
		CompetitionID: plan.Current.ID, OfficialNodes: nodes, Tasks: tasks,
		Assumptions: planAssumptions{WeeklyHours: plan.WeeklyHours, UnannouncedNodes: unannounced},
		UpdatedAt:   plan.UpdatedAt.In(beijing),
	}
}

func planNodes(current competition.Edition, baseline *competition.Edition) ([]planNode, map[string]bool, []string) {
	var previous []competition.OfficialNode
	if baseline != nil {
		previous = baseline.OfficialNodes()
	}
	remaining := make(map[string]competition.OfficialNode, len(previous))
	for _, node := range previous {
		remaining[node.ID] = node
	}
	visible := current.OfficialNodes()
	nodes := make([]planNode, 0, len(visible))
	changed := make(map[string]bool)
	unannounced := make([]string, 0)
	for _, node := range visible {
		before, exists := remaining[node.ID]
		pending := baseline != nil && (!exists || before != node)
		if pending {
			changed[node.ID] = true
		}
		delete(remaining, node.ID)
		date := officialNodeDate(node)
		if date == nil {
			unannounced = append(unannounced, node.Label)
		}
		nodes = append(nodes, planNode{
			ID: node.ID, Changed: pending,
			competitionNode: competitionNode{Kind: node.Kind, Label: node.Label, Date: date, SourceID: node.SourceID},
		})
	}
	for _, node := range previous {
		if _, removed := remaining[node.ID]; removed {
			changed[node.ID] = true
			nodes = append(nodes, planNode{
				ID: node.ID, Changed: true,
				competitionNode: competitionNode{Kind: node.Kind, Label: node.Label + "（已撤下）", SourceID: node.SourceID},
			})
		}
	}
	return nodes, changed, unannounced
}
