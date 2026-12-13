package server

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

var termPattern = regexp.MustCompile(`^[0-9]{4}[12]$`)
var manualCourseID = regexp.MustCompile(`^manual-[A-Za-z0-9-]{1,80}$`)

func (a *api) registerWorkspaceRoutes(account *gin.RouterGroup) {
	auth := account.Group("", a.requireBearer)
	auth.GET("/notifications", a.listNotifications)
	auth.POST("/notifications/:id/read", a.readNotification)
	auth.POST("/notifications/read-all", a.readAllNotifications)
	auth.GET("/notification-preferences", a.getNotificationPreferences)
	auth.PUT("/notification-preferences", a.saveNotificationPreferences)
	auth.POST("/recommendations/:id/hide", a.hideRecommendation)
	auth.DELETE("/recommendations/:id/hide", a.restoreRecommendation)
	auth.GET("/recommendations/hidden", a.listHiddenRecommendations)
	auth.GET("/courses/manual", a.getManualCourses)
	auth.POST("/courses/manual", a.saveManualCourse)
	auth.DELETE("/courses/manual/:id", a.deleteManualCourse)
	auth.GET("/course-dismissals", a.listCourseDismissals)
	auth.POST("/course-dismissals", a.dismissCourse)
	auth.DELETE("/course-dismissals/:key", a.restoreCourse)
	auth.GET("/course-preferences", a.getCoursePreferences)
	auth.PUT("/course-preferences/:id", a.setCoursePreference)
	auth.GET("/schedule/events", a.getScheduleEvents)
	auth.POST("/schedule/events", a.createScheduleEvent)
	auth.DELETE("/schedule/events/:id", a.deleteScheduleEvent)
	auth.GET("/curricula/:id/memberships", a.getMemberships)
	auth.POST("/curricula/:id/memberships", a.saveMembership)
	auth.GET("/curricula/:id/extracurricular-credits", a.getExtracurricularCredits)
	auth.POST("/curricula/:id/extracurricular-credits", a.addExtracurricularCredit)
	auth.DELETE("/curricula/:id/extracurricular-credits/:creditId", a.deleteExtracurricularCredit)
}

func (a *api) getManualCourses(c *gin.Context) {
	items, err := a.store.ManualCourses(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) saveManualCourse(c *gin.Context) {
	var item store.ManualCourse
	if !readJSON(c, &item) {
		return
	}
	item.Name, item.CourseCode = strings.TrimSpace(item.Name), strings.TrimSpace(item.CourseCode)
	switch {
	case item.ID != "" && !manualCourseID.MatchString(item.ID):
		validationError(c, "id", "课程标识无效")
	case !validText(item.Name, 50):
		validationError(c, "name", "课程名须为 1–50 个字符")
	case !termPattern.MatchString(item.Term):
		validationError(c, "term", "请输入五位学期，例如 20261")
	case !validCredits(item.Credits):
		validationError(c, "credits", "学分须大于 0 且不超过 60")
	case !validCategory(item.Category, false):
		validationError(c, "category", "请选择课程类别")
	case utf8.RuneCountInString(item.CourseCode) > 50:
		validationError(c, "courseCode", "课程代码最多 50 字符")
	default:
		saved, err := a.store.SaveManualCourse(c.Request.Context(), currentUser(c).ID, item)
		if err != nil {
			a.fail(c, err)
			return
		}
		c.JSON(http.StatusOK, saved)
	}
}

func (a *api) deleteManualCourse(c *gin.Context) {
	if !a.academicError(c, a.store.DeleteManualCourse(c.Request.Context(), currentUser(c).ID, c.Param("id")), "未找到手动课程") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) getCoursePreferences(c *gin.Context) {
	items, err := a.store.CoursePreferences(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"difficulty": items})
}

func (a *api) setCoursePreference(c *gin.Context) {
	var input struct {
		Difficulty *string `json:"difficulty"`
	}
	id := c.Param("id")
	if !readJSON(c, &input) {
		return
	}
	if !validText(id, 128) || input.Difficulty == nil {
		validationError(c, "difficulty", "请提供课程和难度")
		return
	}
	switch *input.Difficulty {
	case "", "吃力", "正常", "轻松":
	default:
		validationError(c, "difficulty", "请选择有效的难度")
		return
	}
	if err := a.store.SaveCourseDifficulty(c.Request.Context(), currentUser(c).ID, id, *input.Difficulty); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) getScheduleEvents(c *gin.Context) {
	from, to := c.Query("from"), c.Query("to")
	if (from != "" && !validDateOnly(from)) || (to != "" && !validDateOnly(to)) || (from != "" && to != "" && from > to) {
		validationError(c, "date", "日期范围无效")
		return
	}
	items, err := a.store.ScheduleEvents(c.Request.Context(), currentUser(c).ID, from, to)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) createScheduleEvent(c *gin.Context) {
	var item store.ScheduleEvent
	if !readJSON(c, &item) {
		return
	}
	item.Name, item.Content = strings.TrimSpace(item.Name), strings.TrimSpace(item.Content)
	switch {
	case !validText(item.Name, 80):
		validationError(c, "name", "日程名称须为 1–80 个字符")
	case !validDateOnly(item.Date):
		validationError(c, "date", "请选择有效日期")
	case item.Period < 1 || item.Period > 20:
		validationError(c, "period", "节次须为 1–20")
	case utf8.RuneCountInString(item.Content) > 500:
		validationError(c, "content", "备注最多 500 字符")
	default:
		event, err := a.store.CreateScheduleEvent(c.Request.Context(), currentUser(c).ID, item)
		if err != nil {
			a.fail(c, err)
			return
		}
		c.JSON(http.StatusCreated, event)
	}
}

func (a *api) deleteScheduleEvent(c *gin.Context) {
	if !a.academicError(c, a.store.DeleteScheduleEvent(c.Request.Context(), currentUser(c).ID, c.Param("id")), "未找到日程") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) getMemberships(c *gin.Context) {
	items, err := a.store.CurriculumMemberships(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) saveMembership(c *gin.Context) {
	var item store.CurriculumMembership
	if !readJSON(c, &item) {
		return
	}
	if !validText(item.CourseID, 128) || utf8.RuneCountInString(item.ModuleID) > 128 {
		validationError(c, "courseId", "请选择课程和模块")
		return
	}
	if !a.academicError(c, a.store.SetCurriculumMembership(c.Request.Context(), currentUser(c).ID, c.Param("id"), item), "未找到适用的课程或模块") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) getExtracurricularCredits(c *gin.Context) {
	items, err := a.store.ExtracurricularCredits(c.Request.Context(), currentUser(c).ID, c.Param("id"))
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *api) addExtracurricularCredit(c *gin.Context) {
	var item store.ExtracurricularCredit
	if !readJSON(c, &item) {
		return
	}
	item.Name = strings.TrimSpace(item.Name)
	if !validText(item.Name, 80) || (item.Pool != "required" && item.Pool != "elective") || item.Credits < 0.5 || item.Credits > 20 {
		validationError(c, "credits", "请填写名称、学分类别和 0.5–20 学分")
		return
	}
	saved, err := a.store.AddExtracurricularCredit(c.Request.Context(), currentUser(c).ID, c.Param("id"), item)
	if !a.academicError(c, err, "未找到培养方案") {
		c.JSON(http.StatusCreated, saved)
	}
}

func (a *api) deleteExtracurricularCredit(c *gin.Context) {
	if !a.academicError(c, a.store.DeleteExtracurricularCredit(c.Request.Context(), currentUser(c).ID, c.Param("id"), c.Param("creditId")), "未找到课外学分记录") {
		c.Status(http.StatusNoContent)
	}
}

func validText(value string, max int) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= max
}

func validDateOnly(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}

func validCategory(value string, optional bool) bool {
	switch value {
	case "必修", "限选", "任选", "实践":
		return true
	case "":
		return optional
	default:
		return false
	}
}
