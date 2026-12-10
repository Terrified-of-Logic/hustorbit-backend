package server

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

var teamNodeID = regexp.MustCompile(`^[a-z0-9:-]{1,128}$`)

func (a *api) registerTeamRoutes(account *gin.RouterGroup) {
	group := account.Group("/teams", a.requireBearer)
	group.GET("", a.listTeams)
	group.POST("", a.createTeam)
	group.POST("/:id/applications", a.applyToTeam)
	group.PUT("/:id/applications/:applicant", a.decideTeamApplication)
	group.DELETE("/:id/membership", a.leaveTeam)
	group.POST("/:id/tasks", a.addTeamTask)
	group.PUT("/:id/tasks/:task", a.updateTeamTask)
	group.DELETE("/:id/tasks/:task", a.updateTeamTask)
	group.PUT("/:id/nodes/:node", a.setTeamNode)
}
func (a *api) listTeams(c *gin.Context) {
	items, err := a.store.Teams(c.Request.Context(), currentUser(c).ID, c.Query("competitionId"))
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
func (a *api) createTeam(c *gin.Context) {
	var item store.TeamInput
	if !readJSON(c, &item) {
		return
	}
	item.Name, item.Intro = strings.TrimSpace(item.Name), strings.TrimSpace(item.Intro)
	if !validText(item.Name, 50) || !validText(item.Intro, 500) || item.MaxSize < 2 || item.MaxSize > 12 ||
		!cursorIDPattern.MatchString(item.CompetitionID) || len(item.NeededRoles) > 8 {
		validationError(c, "team", "请填写名称、比赛和人数（2–12 人）")
		return
	}
	if item.NeededRoles == nil {
		item.NeededRoles = []string{}
	}
	for _, role := range item.NeededRoles {
		if !validText(role, 20) {
			validationError(c, "neededRoles", "招募方向不合法")
			return
		}
	}
	id, err := a.store.CreateTeam(c.Request.Context(), currentUser(c).ID, item)
	if !a.teamError(c, err) {
		c.JSON(http.StatusCreated, gin.H{"id": id})
	}
}
func (a *api) applyToTeam(c *gin.Context) {
	if !a.teamError(c, a.store.ApplyToTeam(c.Request.Context(), currentUser(c).ID, strings.ToUpper(c.Param("id")))) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) decideTeamApplication(c *gin.Context) {
	var input struct {
		Accept *bool `json:"accept"`
	}
	if !readJSON(c, &input) {
		return
	}
	if input.Accept == nil {
		validationError(c, "accept", "请选择是否同意申请")
		return
	}
	if !a.teamError(c, a.store.DecideTeamApplication(c.Request.Context(), currentUser(c).ID, c.Param("id"), c.Param("applicant"), *input.Accept)) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) leaveTeam(c *gin.Context) {
	if !a.teamError(c, a.store.LeaveTeam(c.Request.Context(), currentUser(c).ID, c.Param("id"))) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) addTeamTask(c *gin.Context) {
	var input struct {
		Title      string  `json:"title"`
		AssigneeID *string `json:"assigneeId"`
	}
	if !readJSON(c, &input) {
		return
	}
	if !validText(input.Title, 100) {
		validationError(c, "title", "任务标题须为 1–100 个字符")
		return
	}
	if !a.teamError(c, a.store.AddTeamTask(c.Request.Context(), currentUser(c).ID, c.Param("id"), strings.TrimSpace(input.Title), input.AssigneeID)) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) updateTeamTask(c *gin.Context) {
	var input struct {
		Done *bool `json:"done"`
	}
	if c.Request.Method == "PUT" {
		if !readJSON(c, &input) {
			return
		}
		if input.Done == nil {
			validationError(c, "done", "请选择完成状态")
			return
		}
	}
	if !a.teamError(c, a.store.UpdateTeamTask(c.Request.Context(), currentUser(c).ID, c.Param("id"), c.Param("task"), input.Done)) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) setTeamNode(c *gin.Context) {
	var input struct {
		Done *bool `json:"done"`
	}
	node := c.Param("node")
	if !readJSON(c, &input) {
		return
	}
	if input.Done == nil || !teamNodeID.MatchString(node) {
		validationError(c, "node", "备战节点不合法")
		return
	}
	if !a.teamError(c, a.store.SetTeamNode(c.Request.Context(), currentUser(c).ID, c.Param("id"), node, *input.Done)) {
		c.Status(http.StatusNoContent)
	}
}
func (a *api) teamError(c *gin.Context, err error) bool {
	if errors.Is(err, store.ErrTeamFull) {
		respondError(c, http.StatusConflict, "TEAM_FULL", "队伍已满员")
		return true
	}
	return a.academicError(c, err, "队伍、成员或申请不存在")
}
