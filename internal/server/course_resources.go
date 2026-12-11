package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
	"hustorbit-backend/internal/textmatch"
)

type materialItem struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	URL           string    `json:"url"`
	Category      string    `json:"category,omitempty"`
	Tags          []string  `json:"tags"`
	DownloadCount int       `json:"downloadCount"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (a *api) courseMaterials(c *gin.Context) {
	page, errPage := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, errSize := strconv.Atoi(c.DefaultQuery("pageSize", "5"))
	if errPage != nil || page < 1 || page > 1000 {
		validationError(c, "page", "页码须在 1–1000 之间")
		return
	}
	if errSize != nil || size < 1 || size > 20 {
		validationError(c, "pageSize", "每页条数须在 1–20 之间")
		return
	}
	binding, refs, ok := a.courseAccess(c)
	if !ok {
		return
	}
	name := refs[0].Name
	query := url.Values{"q": {name}, "page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(size)}}
	result, err := a.bingyan.Fetch(c.Request.Context(), binding, bingyan.WikiSearch, "", query.Encode())
	copyBingyanHeaders(c, result.Headers)
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	data, err := decodeBingyan[bingyan.Page[bingyan.Material]](result)
	if err != nil || data.Items == nil {
		a.bingyanError(c, invalidBingyanResponse())
		return
	}
	slices.SortStableFunc(data.Items, func(left, right bingyan.Material) int {
		return materialMatch(name, right) - materialMatch(name, left)
	})
	items := make([]materialItem, 0, len(data.Items))
	for _, material := range data.Items {
		updatedAt, err := time.Parse(time.RFC3339, material.UpdatedAt)
		if err != nil || strings.TrimSpace(material.ID) == "" || !isWebURL(material.URL) {
			continue
		}
		items = append(items, materialItem{
			ID: material.ID, Title: material.Title, URL: material.URL, Category: material.Category.Name,
			Tags: listOrEmpty(material.Tags), DownloadCount: material.DownloadCount, UpdatedAt: updatedAt.In(beijing),
		})
	}
	if result.Notice != nil {
		c.Header("X-Hustorbit-Stale", "true")
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "page": page, "pageSize": size, "hasMore": data.HasMore})
}

func isWebURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") &&
		parsed.Hostname() != "" && parsed.User == nil
}

func materialMatch(name string, item bingyan.Material) int {
	normalized := textmatch.Normalize(name)
	if textmatch.Normalize(item.Category.Name) == normalized ||
		slices.ContainsFunc(item.Category.Aliases, func(value string) bool {
			return textmatch.Normalize(value) == normalized
		}) {
		return 3
	}
	if slices.ContainsFunc(item.Tags, func(value string) bool { return textmatch.Normalize(value) == normalized }) {
		return 2
	}
	if strings.Contains(textmatch.Normalize(item.Title), normalized) {
		return 1
	}
	return 0
}

type evaluationReview struct {
	ID             string    `json:"id"`
	Rating         string    `json:"rating"`
	Content        string    `json:"content"`
	Author         string    `json:"author"`
	Anonymous      bool      `json:"anonymous"`
	FinalExamIntel bool      `json:"finalExamIntel"`
	Likes          int       `json:"likes"`
	ReplyCount     int       `json:"replyCount"`
	Time           time.Time `json:"time"`
}

func (a *api) fetchCourseDetail(ctx context.Context, binding store.BingyanBinding, ref store.CourseRef) (bingyan.Detail, bingyan.Result, error) {
	query := url.Values{"name": {catalogCourseName(ref.Name)}}
	if ref.Teacher != "" {
		query.Set("teacher", ref.Teacher)
	}
	result, err := a.bingyan.Fetch(ctx, binding, bingyan.CourseDetail, "", query.Encode())
	if err != nil {
		return bingyan.Detail{}, result, err
	}
	detail, err := decodeBingyan[bingyan.Detail](result)
	if err == nil && strings.TrimSpace(detail.Name) == "" {
		err = invalidBingyanResponse()
	}
	return detail, result, err
}

// Hustoday prefixes course names with timetable labels such as "[工训]".
func catalogCourseName(name string) string {
	name = strings.TrimSpace(name)
	if label, title, ok := strings.Cut(name, "\n"); ok && strings.HasPrefix(label, "[") && strings.HasSuffix(strings.TrimSpace(label), "]") {
		name = strings.TrimSpace(title)
	}
	return strings.Join(strings.Fields(name), " ")
}

func missingCourseDetail(err error) bool {
	var issue *bingyan.Issue
	return errors.As(err, &issue) && (issue.Status == http.StatusNotFound || issue.Code == "VALIDATION_FAILED")
}

func (a *api) lookupCourseEvaluation(ctx context.Context, binding store.BingyanBinding, ref store.CourseRef) (bingyan.Detail, bingyan.Result, error) {
	title := catalogCourseName(ref.Name)
	var result bingyan.Result
	if title == "" {
		return bingyan.Detail{}, result, nil
	}
	if utf8.RuneCountInString(title) <= 100 && utf8.RuneCountInString(ref.Teacher) <= 100 {
		detail, initial, err := a.fetchCourseDetail(ctx, binding, ref)
		if err == nil || !missingCourseDetail(err) {
			return detail, initial, err
		}
		result = initial
	}

	runes := []rune(title)
	keyword := string(runes[:min(50, len(runes))])
	query := url.Values{"keyword": {keyword}, "page_size": {"50"}}
	result, err := a.bingyan.Fetch(ctx, binding, bingyan.Search, "", query.Encode())
	var issue *bingyan.Issue
	if errors.As(err, &issue) && issue.Status == http.StatusNotFound {
		return bingyan.Detail{}, result, nil
	}
	if err != nil {
		return bingyan.Detail{}, result, err
	}
	search, err := decodeBingyan[bingyan.Page[bingyan.Course]](result)
	if err != nil {
		return bingyan.Detail{}, result, err
	}
	var sameTitle, sameTeacher []bingyan.Course
	teachers := strings.FieldsFunc(ref.Teacher, func(r rune) bool { return strings.ContainsRune("、,，;；/\n", r) })
	for _, course := range search.Items {
		if textmatch.Normalize(course.Name) != textmatch.Normalize(title) {
			continue
		}
		sameTitle = append(sameTitle, course)
		if slices.ContainsFunc(teachers, func(teacher string) bool {
			return textmatch.Normalize(teacher) == textmatch.Normalize(course.Teacher)
		}) {
			sameTeacher = append(sameTeacher, course)
		}
	}
	var match bingyan.Course
	switch {
	case len(sameTeacher) == 1:
		match = sameTeacher[0]
	case len(sameTitle) == 1 && !search.HasMore:
		match = sameTitle[0]
	default:
		return bingyan.Detail{}, result, nil
	}
	detail, result, err := a.fetchCourseDetail(ctx, binding, store.CourseRef{Name: match.Name, Teacher: match.Teacher})
	if missingCourseDetail(err) {
		err = nil
	}
	return detail, result, err
}

func (a *api) courseEvaluation(c *gin.Context) {
	binding, refs, ok := a.courseAccess(c)
	if !ok {
		return
	}
	detail, result, err := a.lookupCourseEvaluation(c.Request.Context(), binding, refs[0])
	copyBingyanHeaders(c, result.Headers)
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	ratings := map[string]int{"很赞": 0, "一般": 0, "糟糕": 0, "没听": 0}
	for rating := range ratings {
		ratings[rating] = detail.Ratings[rating]
	}
	reviews := make([]evaluationReview, 0, min(len(detail.Reviews), 20))
	for _, review := range detail.Reviews {
		if len(reviews) == 20 {
			break
		}
		when, err := time.Parse(time.RFC3339, review.Time)
		if _, validRating := ratings[review.Rating]; err != nil || !validRating {
			continue
		}
		reviews = append(reviews, evaluationReview{ID: review.ID, Rating: review.Rating, Content: review.Content,
			Author: review.Author, Anonymous: review.Anonymous, FinalExamIntel: review.FinalExamIntel,
			Likes: review.Likes, ReplyCount: review.ReplyCount, Time: when.In(beijing)})
	}
	if result.Notice != nil {
		c.Header("X-Hustorbit-Stale", "true")
	}
	c.JSON(http.StatusOK, gin.H{
		"name": detail.Name, "teacher": detail.Teacher, "quality": detail.Quality, "reviewCount": detail.ReviewCount,
		"completionCount": detail.CompletionCount, "ratings": ratings, "reviews": reviews,
		"cachedAt": result.FetchedAt.In(beijing),
	})
}
