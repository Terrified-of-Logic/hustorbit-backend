package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/bingyan"
	"hustorbit-backend/internal/store"
)

type homeCard struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	TargetID    string   `json:"targetId"`
	Reason      string   `json:"reason"`
	Status      string   `json:"status,omitempty"`
	DueDate     *string  `json:"dueDate,omitempty"`
	URL         string   `json:"url,omitempty"`
	FitCoverage *int     `json:"fitCoverage,omitempty"`
	Fit         *int     `json:"fit,omitempty"`
	Unknowns    []string `json:"unknowns,omitempty"`
}

func fitOf(card homeCard) int {
	if card.Fit == nil {
		return 0
	}
	return *card.Fit
}

type homeHotPost struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Publisher   string `json:"publisher"`
	PublishedAt string `json:"publishedAt"`
}

func (a *api) home(c *gin.Context) {
	user, ctx := currentUser(c), c.Request.Context()
	profile, err := a.store.Profile(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(c, err)
		return
	}
	settings, err := a.store.AISettings(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	hidden, err := a.store.HiddenRecommendations(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	editions, err := a.store.Competitions(ctx)
	if err != nil {
		a.fail(c, err)
		return
	}
	now := time.Now()
	scope := scopeOfProfile(profile)
	events, err := a.refreshNotifications(ctx, user.ID, scope, now)
	if err != nil {
		a.fail(c, err)
		return
	}
	slices.SortStableFunc(events, func(left, right store.NotificationEvent) int {
		date := func(e store.NotificationEvent) string {
			if e.DueDate == nil {
				return "9999"
			}
			return *e.DueDate
		}
		return strings.Compare(date(left), date(right))
	})
	cards := []homeCard{}
	if scope.complete() {
		scope.policy, err = a.store.ApplicablePolicy(ctx, scope.college, scope.cohort)
		if err != nil {
			a.fail(c, err)
			return
		}
	}
	scored, err := a.newRanking(ctx, user.ID, profile, scope, now)
	if err != nil {
		a.fail(c, err)
		return
	}
	for _, edition := range editions {
		item, ok := toCompetitionItem(edition.Edition, now)
		id := "competition:" + edition.ID
		if !scope.complete() || !ok || item.Status != "open" || hidden[id] {
			continue
		}
		status := recognitionStatus(recognitionItems(edition.Edition, scope, false))
		if !listedRecognition(status) {
			continue
		}
		reason, unknowns := "当前可报名", []string(nil)
		var fit *int
		if scored.personalized {
			ranked := scored.apply(edition.Edition, &item, status, now)
			if !ranked.Eligible {
				continue
			}
			reason, unknowns = ranked.Reason, ranked.Unknowns
			value := ranked.Fit
			fit = &value
		}
		cards = append(cards, homeCard{ID: id, Type: "competition", Title: item.Name, TargetID: item.ID, Reason: reason,
			Status: item.Status, DueDate: item.RegistrationEnd, Fit: fit, FitCoverage: item.FitCoverage, Unknowns: unknowns})
	}
	slices.SortFunc(cards, func(left, right homeCard) int {
		if byFit := fitOf(right) - fitOf(left); byFit != 0 {
			return byFit
		}
		date := func(card homeCard) string {
			if card.DueDate == nil {
				return "9999"
			}
			return *card.DueDate
		}
		if byDate := strings.Compare(date(left), date(right)); byDate != 0 {
			return byDate
		}
		return strings.Compare(left.TargetID, right.TargetID)
	})
	binding, err := a.store.BingyanBinding(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	progress, err := a.homeProgress(ctx, user.ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	materials, hot := a.homeBingyan(ctx, binding, hidden)
	cards = append(cards[:min(len(cards), 4)], materials...)
	c.JSON(http.StatusOK, gin.H{"personalized": settings.Personalization, "asOf": now.In(beijing).Format(time.DateOnly),
		"todos": events[:min(len(events), 12)], "cards": cards, "hot": hot, "progress": progress})
}

func (a *api) homeBingyan(ctx context.Context, binding store.BingyanBinding, hidden map[string]bool) ([]homeCard, []homeHotPost) {
	materials, hot := []homeCard{}, []homeHotPost{}
	if binding.Status != "connected" {
		return materials, hot
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	hotDone := make(chan []homeHotPost, 1)
	go func() {
		posts := []homeHotPost{}
		result, err := a.bingyan.Fetch(ctx, binding, bingyan.HotPosts, "", "page_size=5")
		if err == nil {
			data, err := decodeBingyan[bingyan.Page[struct {
				ID          string `json:"id"`
				Title       string `json:"title"`
				Content     string `json:"content"`
				PublishedAt string `json:"publish_time"`
				Publisher   struct {
					Nickname string `json:"nickname"`
				} `json:"publisher"`
			}]](result)
			if err == nil {
				for _, post := range data.Items {
					posts = append(posts, homeHotPost{ID: post.ID, Title: post.Title, Content: post.Content,
						PublishedAt: post.PublishedAt, Publisher: post.Publisher.Nickname})
				}
			}
		}
		hotDone <- posts
	}()

	termResult, err := a.bingyan.Fetch(ctx, binding, bingyan.Terms, "", "")
	if err == nil {
		terms, err := decodeBingyan[struct {
			Terms []bingyan.Term `json:"terms"`
		}](termResult)
		if err == nil {
			for _, term := range terms.Terms {
				if !term.Current {
					continue
				}
				materials = a.homeMaterials(ctx, binding, term.ID, hidden)
				break
			}
		}
	}
	return materials, <-hotDone
}

func (a *api) homeMaterials(ctx context.Context, binding store.BingyanBinding, termID string, hidden map[string]bool) []homeCard {
	items := []homeCard{}
	result, err := a.bingyan.Fetch(ctx, binding, bingyan.TermDetail, termID, "")
	if err != nil {
		return items
	}
	timetable, err := decodeBingyan[bingyan.Timetable](result)
	if err != nil {
		return items
	}
	seen := map[string]bool{}
	searched := 0
	for _, row := range timetable.Courses {
		if searched == 4 || len(items) == 3 || ctx.Err() != nil {
			break
		}
		name := strings.TrimSpace(row.Name)
		if row.Custom || name == "" || seen[name] {
			continue
		}
		seen[name] = true
		searched++
		search := newMaterialSearch(name)
		found, _, err := a.lookupCourseMaterials(ctx, binding, search, 1, 5)
		if err != nil {
			continue
		}
		for _, material := range found.Items {
			id := "material:" + material.ID
			if hidden[id] || seen[id] || material.ID == "" || !isWebURL(material.URL) || search.match(material) == 0 {
				continue
			}
			seen[id] = true
			items = append(items, homeCard{ID: id, Type: "material", Title: material.Title, TargetID: name, Reason: "本学期在修：" + name, URL: material.URL})
			break
		}
	}
	return items
}
