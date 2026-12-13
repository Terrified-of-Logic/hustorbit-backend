package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/unicode/norm"

	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
	"hustorbit-backend/internal/textmatch"
)

type materialItem struct {
	MatchScore    int       `json:"matchScore"`
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	URL           string    `json:"url"`
	Category      string    `json:"category,omitempty"`
	Tags          []string  `json:"tags"`
	DownloadCount int       `json:"downloadCount"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// Only resolve manual names from the authenticated account. Manual IDs must
// never grant access to synced grades, credit confirmations or evaluations.
func (a *api) materialAccess(c *gin.Context) (store.BingyanBinding, []store.CourseRef, bool) {
	if c.Query("source") != "manual" {
		return a.courseAccess(c)
	}
	ctx, user := c.Request.Context(), currentUser(c)
	binding, err := a.store.BingyanBinding(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return binding, nil, false
	}
	courses, err := a.store.ManualCourses(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return binding, nil, false
	}
	for _, course := range courses {
		if course.ID == c.Param("courseId") {
			return binding, []store.CourseRef{{ID: course.ID, Name: course.Name}}, true
		}
	}
	respondError(c, http.StatusNotFound, "NOT_FOUND", "当前账号未找到该课程")
	return binding, nil, false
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
	binding, refs, ok := a.materialAccess(c)
	if !ok {
		return
	}
	search := newMaterialSearch(refs[0].Name)
	data, result, err := a.lookupCourseMaterials(c.Request.Context(), binding, search, page, size)
	copyBingyanHeaders(c, result.Headers)
	if err != nil {
		a.bingyanError(c, err)
		return
	}
	items := make([]materialItem, 0, len(data.Items))
	for _, material := range data.Items {
		updatedAt, err := time.Parse(time.RFC3339, material.UpdatedAt)
		if err != nil || strings.TrimSpace(material.Title) == "" {
			continue
		}
		items = append(items, materialItem{
			MatchScore: search.match(material), ID: material.ID, Title: material.Title, URL: material.URL, Category: material.Category.Name,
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

type materialSearch struct {
	query string
	keys  []string
}

var (
	materialCourseQualifier = regexp.MustCompile(`\s*(?:\([^()]*\)|\[[^\[\]]*\]|【[^【】]*】)$`)
	materialCourseEdition   = regexp.MustCompile(`(\p{Han})[\s-]*(?:[A-Za-z][0-9]?|[IVXLCDMivxlcdm]{2,5}|[0-9]{1,2})$`)
	materialCourseEnglish   = regexp.MustCompile(`(?i)\)\s*[a-z][a-z ]{2,}(?:\([ivxlcdm0-9]+\))?$`)
	wikiCategoryID          = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)
	materialNameBrackets    = strings.NewReplacer("(", "", ")", "", "[", "", "]", "", "【", "", "】", "")
)

func materialNameKey(name string) string {
	return materialNameBrackets.Replace(textmatch.Normalize(name))
}

func newMaterialSearch(name string) materialSearch {
	title := catalogCourseName(norm.NFKC.String(name))
	// Catalog titles can append an English translation after a parenthesized edition.
	title = materialCourseEnglish.ReplaceAllString(title, ")")
	search := materialSearch{}
	for {
		if key := materialNameKey(title); key != "" && !slices.Contains(search.keys, key) {
			search.keys = append(search.keys, key)
		}
		shorter := materialCourseQualifier.ReplaceAllString(title, "")
		if shorter == title {
			shorter = materialCourseEdition.ReplaceAllString(title, "$1")
		}
		if shorter == title || materialNameKey(shorter) == "" {
			break
		}
		title = shorter
	}

	// Wiki search treats q as an ordered subsequence with at most 30 non-space characters.
	query := []rune(strings.Join(strings.Fields(title), ""))
	search.query = string(query[:min(30, len(query))])
	return search
}

func (search materialSearch) match(item bingyan.Material) int {
	category := item.Category
	title := materialNameKey(item.Title)
	has := func(values []string, key string) bool {
		return slices.ContainsFunc(values, func(value string) bool { return materialNameKey(value) == key })
	}
	for index, key := range search.keys {
		bonus := (len(search.keys) - index - 1) * 3
		switch {
		case materialNameKey(category.Name) == key || has(category.Aliases, key):
			return bonus + 3
		case has(item.Tags, key):
			return bonus + 2
		case strings.Contains(title, key):
			return bonus + 1
		}
	}
	return 0
}

func (a *api) lookupCourseMaterials(ctx context.Context, binding store.BingyanBinding, search materialSearch, page, size int) (bingyan.Page[bingyan.Material], bingyan.Result, error) {
	if search.query == "" {
		return bingyan.Page[bingyan.Material]{}, bingyan.Result{}, nil
	}
	// Prefer a unique course category, including aliases and semester variants.
	// The keyword search only indexes material titles, descriptions, and tags.
	category, err := a.wikiMaterialCategory(ctx, binding, search)
	var expired *bingyan.Expired
	if errors.As(err, &expired) {
		return bingyan.Page[bingyan.Material]{}, bingyan.Result{}, err
	}
	fetch := func(key, value string, page int) (bingyan.Page[bingyan.Material], bingyan.Result, error) {
		query := url.Values{key: {value}, "page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(size)}}
		result, err := a.bingyan.Fetch(ctx, binding, bingyan.WikiSearch, "", query.Encode())
		if err != nil {
			return bingyan.Page[bingyan.Material]{}, result, err
		}
		data, err := decodeBingyan[bingyan.Page[bingyan.Material]](result)
		return data, result, err
	}
	categoryID := category.ID
	var data bingyan.Page[bingyan.Material]
	var result bingyan.Result
	if categoryID != "" {
		// Use the same query on every page, including when the category has no files.
		data, result, err = fetch("category_id", categoryID, 1)
		if err != nil {
			return data, result, err
		}
		if len(data.Items) == 0 && !data.HasMore {
			categoryID = ""
		} else if page > 1 {
			data, result, err = fetch("category_id", categoryID, page)
		}
	}
	if categoryID != "" {
		// Some category pages omit category metadata on the individual rows.
		for i := range data.Items {
			if data.Items[i].Category.Name == "" {
				data.Items[i].Category = category
			}
		}
	} else {
		data, result, err = fetch("q", search.query, page)
	}
	if err != nil {
		return data, result, err
	}
	// Some empty upstream pages are serialized as null. Keep pagination metadata
	// and skip unusable rows before choosing material for the list or the dashboard.
	data.Items = slices.DeleteFunc(data.Items, func(item bingyan.Material) bool {
		return strings.TrimSpace(item.ID) == "" || !isWebURL(item.URL)
	})
	slices.SortStableFunc(data.Items, func(left, right bingyan.Material) int {
		return search.match(right) - search.match(left)
	})
	return data, result, nil
}

func (a *api) wikiMaterialCategory(ctx context.Context, binding store.BingyanBinding, search materialSearch) (bingyan.WikiCategory, error) {
	if len(search.keys) == 0 {
		return bingyan.WikiCategory{}, nil
	}
	query := url.Values{"parent": {"课程"}, "q": {search.query}, "page_size": {"20"}}
	result, err := a.bingyan.Fetch(ctx, binding, bingyan.WikiCategories, "", query.Encode())
	if err != nil {
		return bingyan.WikiCategory{}, err
	}
	categories, err := decodeBingyan[bingyan.Page[bingyan.WikiCategory]](result)
	if err != nil {
		return bingyan.WikiCategory{}, err
	}
	for _, key := range search.keys {
		var found bingyan.WikiCategory
		for _, category := range categories.Items {
			if !wikiCategoryID.MatchString(category.ID) || (materialNameKey(category.Name) != key &&
				!slices.ContainsFunc(category.Aliases, func(alias string) bool { return materialNameKey(alias) == key })) {
				continue
			}
			if found.ID != "" && found.ID != category.ID {
				return bingyan.WikiCategory{}, nil
			}
			found = category
		}
		if found.ID != "" {
			return found, nil
		}
	}
	return bingyan.WikiCategory{}, nil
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
