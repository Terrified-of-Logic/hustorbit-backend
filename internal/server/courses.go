package server

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
	"hustorbit-backend/internal/textmatch"
)

type courseTerm struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
	Weeks     int    `json:"weeks"`
	Current   bool   `json:"current"`
}

type courseLesson struct {
	Weekday     int    `json:"weekday"`
	Weeks       []int  `json:"weeks"`
	StartPeriod int    `json:"startPeriod"`
	EndPeriod   int    `json:"endPeriod"`
	Teacher     string `json:"teacher,omitempty"`
	Location    string `json:"location,omitempty"`
}

type courseItem struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Teacher string         `json:"teacher"`
	Custom  *bool          `json:"custom,omitempty"`
	Lessons []courseLesson `json:"lessons,omitempty"`
	Type    string         `json:"type,omitempty"`
	Term    string         `json:"term,omitempty"`
	Matched *bool          `json:"matched,omitempty"`
	Quality *float64       `json:"quality,omitempty"`
	Credits creditInfo     `json:"credits"`
}

type coursesResponse struct {
	Binding   bindingResponse `json:"binding"`
	Stale     bool            `json:"stale"`
	Notice    *bingyanNotice  `json:"notice"`
	Term      *courseTerm     `json:"term"`
	Schedule  []courseItem    `json:"schedule"`
	Completed []courseItem    `json:"completed"`
	Events    []bingyan.Event `json:"events,omitempty"`
}

func emptyCourses(binding store.BingyanBinding) coursesResponse {
	return coursesResponse{Binding: presentBinding(binding), Schedule: []courseItem{}, Completed: []courseItem{}}
}

func (a *api) listCourses(c *gin.Context) {
	ctx := c.Request.Context()
	binding, err := a.store.BingyanBinding(ctx, currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	if binding.Status != "connected" {
		c.JSON(http.StatusOK, emptyCourses(binding))
		return
	}
	response, err := a.loadCourses(ctx, binding, c.Query("termId"))
	var expired *bingyan.Expired
	switch {
	case errors.As(err, &expired):
		c.JSON(http.StatusOK, emptyCourses(expired.Binding))
	case err != nil:
		a.bingyanError(c, err)
	default:
		if response.Notice != nil && response.Notice.RetryAfterSeconds != nil {
			c.Header("Retry-After", strconv.Itoa(*response.Notice.RetryAfterSeconds))
		}
		c.JSON(http.StatusOK, response)
	}
}

func (a *api) loadCourses(ctx context.Context, binding store.BingyanBinding, requestedTerm string) (coursesResponse, error) {
	response := emptyCourses(binding)
	termsResult, err := a.bingyan.Fetch(ctx, binding, bingyan.Terms, "", "")
	if err != nil {
		return response, err
	}
	terms, err := decodeBingyan[struct {
		Terms []bingyan.Term `json:"terms"`
	}](termsResult)
	if err != nil || terms.Terms == nil {
		return response, invalidBingyanResponse()
	}
	response.recordNotice(termsResult)

	var timetable *bingyan.Timetable
	for _, term := range terms.Terms {
		if (requestedTerm != "" && term.ID == requestedTerm) || (requestedTerm == "" && term.Current) {
			result, err := a.bingyan.Fetch(ctx, binding, bingyan.TermDetail, term.ID, "")
			if err != nil {
				return response, err
			}
			data, err := decodeBingyan[bingyan.Timetable](result)
			if err != nil || data.ID != term.ID || data.Courses == nil || !validTerm(data.Term) {
				return response, invalidBingyanResponse()
			}
			response.recordNotice(result)
			timetable = &data
			break
		}
	}
	if requestedTerm != "" && timetable == nil {
		return response, &bingyan.Issue{Status: http.StatusNotFound, Code: "NOT_FOUND", Message: "未找到该同步学期"}
	}

	completedResult, err := a.bingyan.Fetch(ctx, binding, bingyan.Completed, "", "")
	if err != nil {
		return response, err
	}
	completed, err := decodeBingyan[bingyan.Page[bingyan.CompletedCourse]](completedResult)
	if err != nil || completed.Items == nil {
		return response, invalidBingyanResponse()
	}
	response.recordNotice(completedResult)

	var refs []store.CourseRef
	if timetable != nil {
		t := timetable.Term
		response.Term = &courseTerm{ID: t.ID, Name: t.Name, StartDate: t.StartDate, EndDate: t.EndDate, Weeks: t.Weeks, Current: t.Current}
		response.Events = timetable.Events
		for _, row := range timetable.Courses {
			item := scheduleItem(row, t.ID)
			response.Schedule = append(response.Schedule, item)
			if !row.Custom {
				refs = append(refs, item.ref())
			}
		}
	}
	for _, row := range completed.Items {
		item := completedItem(row)
		response.Completed = append(response.Completed, item)
		refs = append(refs, item.ref())
	}
	if err := a.store.SaveBingyanCourses(ctx, binding, refs); err != nil {
		return response, err
	}
	credits, err := a.loadCreditContext(ctx, binding)
	if err != nil {
		return response, err
	}
	catalog := make(map[string]*creditCandidate)
	catalogCtx, cancelCatalog := context.WithTimeout(ctx, 2*time.Second)
	defer cancelCatalog()
	for _, items := range [][]courseItem{response.Schedule, response.Completed} {
		for i := range items {
			item := &items[i]
			item.Credits = creditInfo{Status: "missing"}
			if item.Custom != nil && *item.Custom {
				continue
			}
			// The timetable omits the course type. Only use a verified alias or a type supplied by Bingyan.
			if item.Type == "" && textmatch.Normalize(item.Name) == textmatch.Normalize("《四书》导读（思政）") {
				item.Type = "pe"
			}
			refs := []store.CourseRef{item.ref()}
			resolved := credits.resolve(refs, nil)
			if resolved.info.Status == "missing" && item.Type == "pe" {
				value, checked := catalog[item.ID]
				if !checked && len(catalog) < 4 && catalogCtx.Err() == nil {
					value, _ = a.catalogCredit(catalogCtx, binding, item.ref())
					catalog[item.ID] = value
				}
				if value != nil {
					resolved = credits.resolve(refs, value)
				}
			}
			item.Credits = resolved.info
		}
	}
	latest, err := a.store.BingyanBinding(ctx, binding.UserID)
	if err != nil {
		return response, err
	}
	if latest.Generation != binding.Generation || latest.Status != "connected" {
		return response, store.ErrBingyanBindingChanged
	}
	response.Binding = presentBinding(latest)
	return response, nil
}

func (r *coursesResponse) recordNotice(result bingyan.Result) {
	if result.Notice != nil {
		r.Stale = true
		if r.Notice == nil || result.Notice.Code == "BINGYAN_RATE_LIMITED" {
			r.Notice = noticeOf(result.Notice)
		}
	}
}

func validTerm(term bingyan.Term) bool {
	if term.ID == "" || term.Weeks < 0 {
		return false
	}
	_, startErr := time.Parse(time.DateOnly, term.StartDate)
	_, endErr := time.Parse(time.DateOnly, term.EndDate)
	return startErr == nil && endErr == nil
}

func scheduleItem(row bingyan.ScheduledCourse, term string) courseItem {
	var teachers []string
	seen := make(map[string]bool)
	lessons := make([]courseLesson, 0, len(row.Lessons))
	for _, lesson := range row.Lessons {
		teacher := strings.TrimSpace(lesson.Teacher)
		if teacher != "" && !seen[teacher] {
			teachers = append(teachers, teacher)
			seen[teacher] = true
		}
		if lesson.Weekday < 1 || lesson.Weekday > 7 || lesson.StartPeriod < 1 || lesson.EndPeriod < lesson.StartPeriod {
			continue
		}
		weeks := make([]int, 0, len(lesson.Weeks))
		for _, week := range lesson.Weeks {
			if week > 0 {
				weeks = append(weeks, week)
			}
		}
		lessons = append(lessons, courseLesson{Weekday: lesson.Weekday, Weeks: weeks, StartPeriod: lesson.StartPeriod,
			EndPeriod: lesson.EndPeriod, Teacher: teacher, Location: lesson.Location})
	}
	ref := makeCourseRef(row.Name, strings.Join(teachers, "、"), term)
	return courseItem{ID: ref.ID, Name: ref.Name, Teacher: ref.Teacher, Custom: &row.Custom, Term: term, Lessons: lessons}
}

func completedItem(row bingyan.CompletedCourse) courseItem {
	ref := makeCourseRef(row.Name, row.Teacher, row.Term)
	item := courseItem{ID: ref.ID, Name: ref.Name, Teacher: ref.Teacher, Term: ref.Term, Matched: &row.Matched, Quality: row.Quality}
	switch row.Type {
	case "pe", "re", "me", "le", "phy":
		item.Type = row.Type
	}
	return item
}

func (item courseItem) ref() store.CourseRef {
	return store.CourseRef{ID: item.ID, Name: item.Name, Teacher: item.Teacher, Term: item.Term}
}

func makeCourseRef(name, teacher, term string) store.CourseRef {
	name, teacher = strings.TrimSpace(name), strings.TrimSpace(teacher)
	// This digest implements the frontend's stable course identifier, not a credential.
	sum := sha1.Sum([]byte(name + "|" + teacher))
	return store.CourseRef{ID: "by-" + hex.EncodeToString(sum[:6]), Name: name, Teacher: teacher, Term: term}
}

func (a *api) rememberRawCourses(ctx context.Context, binding store.BingyanBinding, route bingyan.Route, body []byte) error {
	var refs []store.CourseRef
	switch route {
	case bingyan.TermDetail:
		var data bingyan.Timetable
		if json.Unmarshal(body, &data) == nil {
			for _, course := range data.Courses {
				if !course.Custom {
					refs = append(refs, scheduleItem(course, data.ID).ref())
				}
			}
		}
	case bingyan.Completed:
		var data bingyan.Page[bingyan.CompletedCourse]
		if json.Unmarshal(body, &data) == nil {
			for _, course := range data.Items {
				refs = append(refs, makeCourseRef(course.Name, course.Teacher, course.Term))
			}
		}
	case bingyan.Search:
		var data bingyan.Page[bingyan.Course]
		if json.Unmarshal(body, &data) == nil {
			for _, course := range data.Items {
				refs = append(refs, makeCourseRef(course.Name, course.Teacher, ""))
			}
		}
	case bingyan.CourseDetail:
		var data bingyan.Course
		if json.Unmarshal(body, &data) == nil && strings.TrimSpace(data.Name) != "" {
			refs = append(refs, makeCourseRef(data.Name, data.Teacher, ""))
		}
	}
	return a.store.SaveBingyanCourses(ctx, binding, refs)
}

func decodeBingyan[T any](result bingyan.Result) (T, error) {
	var data T
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return data, invalidBingyanResponse()
	}
	return data, nil
}
