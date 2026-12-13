package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) listCourseDismissals(c *gin.Context) {
	keys, err := a.store.CourseDismissals(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"keys": keys})
}

// dismissCourse hides one course row from the user's course lists without
// touching the Bingyan feed or grade records.
func (a *api) dismissCourse(c *gin.Context) {
	var input struct {
		Key string `json:"key"`
	}
	if !readJSON(c, &input) {
		return
	}
	if err := a.store.DismissCourse(c.Request.Context(), currentUser(c).ID, input.Key); err != nil {
		if errors.Is(err, store.ErrInvalidCourseKey) {
			validationError(c, "key", err.Error())
			return
		}
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) restoreCourse(c *gin.Context) {
	if err := a.store.RestoreCourse(c.Request.Context(), currentUser(c).ID, c.Param("key")); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
