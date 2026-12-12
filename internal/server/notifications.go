package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) refreshNotifications(ctx context.Context, userID int64, scope recognitionScope, now time.Time) ([]store.NotificationEvent, error) {
	watches, err := a.store.NotificationWatches(ctx, userID)
	if err != nil {
		return nil, err
	}
	today := now.In(beijing).Format(time.DateOnly)
	weekEnd := now.In(beijing).AddDate(0, 0, 7).Format(time.DateOnly)
	taskEnd := now.In(beijing).AddDate(0, 0, 3).Format(time.DateOnly)
	events := []store.NotificationEvent{}
	for _, watch := range watches {
		item, visible := toCompetitionItem(watch.Edition, now)
		if !visible {
			continue
		}
		if date := item.RegistrationEnd; item.Status == "open" && date != nil && today <= *date && *date <= weekEnd {
			events = append(events, store.NotificationEvent{EventType: "favorite_deadline_soon", EventID: item.ID, TargetID: item.ID,
				Version: *date, Title: item.Name + "报名即将截止", DueDate: date})
		}
		baseline := watch.Acknowledged
		if baseline == nil {
			baseline = watch.Prior
		}
		if baseline != nil {
			nodes, changed, _ := planNodes(watch.Edition, baseline)
			versions := map[string]string{}
			for _, node := range watch.Edition.OfficialNodes() {
				versions[node.ID] = eventVersion(node)
			}
			for _, node := range nodes {
				if !changed[node.ID] {
					continue
				}
				version := versions[node.ID]
				if version == "" {
					version = eventVersion(node)
				}
				events = append(events, store.NotificationEvent{EventType: "deadline_changed", EventID: item.ID + ":" + node.ID, TargetID: item.ID,
					Version: version, Title: item.Name + " · " + node.Label + "有变更", DueDate: node.Date})
			}
		}
		if watch.Prior != nil && scope.college != "" && scope.cohort != 0 {
			prior := recognitionItems(*watch.Prior, scope, false)
			current := recognitionItems(watch.Edition, scope, false)
			if eventVersion(prior) != eventVersion(current) {
				events = append(events, store.NotificationEvent{EventType: "recognition_changed", EventID: item.ID, TargetID: item.ID,
					Version: eventVersion(current), Title: item.Name + "的学院认定有变更"})
			}
		}
		for _, task := range watch.Tasks {
			if !task.Done && task.DueDate != nil && *task.DueDate <= taskEnd {
				events = append(events, store.NotificationEvent{EventType: "task_due", EventID: item.ID + ":" + task.ID, TargetID: item.ID,
					Version: *task.DueDate, Title: task.Title, DueDate: task.DueDate})
			}
		}
	}
	if err := a.store.SaveNotificationEvents(ctx, userID, events); err != nil {
		return nil, err
	}
	return events, nil
}

func eventVersion(input any) string {
	body, _ := json.Marshal(input)
	hash := sha256.Sum256(body)
	return fmt.Sprintf("%x", hash[:12])
}

func (a *api) listNotifications(c *gin.Context) {
	var afterAt int64
	var afterID string
	if raw := c.Query("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		at, id, found := strings.Cut(string(decoded), ":")
		value, parseErr := strconv.ParseInt(at, 10, 64)
		if err != nil || parseErr != nil || !found || !strings.HasPrefix(id, "nt_") {
			validationError(c, "cursor", "分页游标不合法")
			return
		}
		afterAt, afterID = value, id
	}
	ctx, user := c.Request.Context(), currentUser(c)
	profile, err := a.store.Profile(ctx, user.ID)
	if err != nil && !store.IsMissing(err) {
		a.fail(c, err)
		return
	}
	if _, err := a.refreshNotifications(ctx, user.ID, scopeOfProfile(profile), time.Now()); err != nil {
		a.fail(c, err)
		return
	}
	items, err := a.store.Notifications(ctx, user.ID, afterAt, afterID, 21)
	if err != nil {
		a.fail(c, err)
		return
	}
	var next *string
	if len(items) > 20 {
		items = items[:20]
		last := items[len(items)-1]
		value := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%s", last.CreatedAt.UnixMilli(), last.ID)))
		next = &value
	}
	for i := range items {
		items[i].CreatedAt = items[i].CreatedAt.In(beijing)
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "nextCursor": next})
}

func (a *api) readNotification(c *gin.Context) {
	if !a.academicError(c, a.store.ReadNotifications(c.Request.Context(), currentUser(c).ID, c.Param("id")), "未找到通知") {
		c.Status(http.StatusNoContent)
	}
}

func (a *api) readAllNotifications(c *gin.Context) {
	if err := a.store.ReadNotifications(c.Request.Context(), currentUser(c).ID, ""); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) getNotificationPreferences(c *gin.Context) {
	items, err := a.store.NotificationPreferences(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

func (a *api) saveNotificationPreferences(c *gin.Context) {
	var input map[string]*bool
	if !readJSON(c, &input) {
		return
	}
	items := map[string]bool{}
	for key, value := range input {
		if value == nil || !slices.Contains(store.NotificationKinds[:], key) {
			validationError(c, key, "请选择有效通知类型")
			return
		}
		items[key] = *value
	}
	if err := a.store.SaveNotificationPreferences(c.Request.Context(), currentUser(c).ID, items); err != nil {
		a.fail(c, err)
		return
	}
	a.getNotificationPreferences(c)
}

func (a *api) hideRecommendation(c *gin.Context) {
	id := c.Param("id")
	if !validText(id, 160) {
		validationError(c, "id", "推荐标识无效")
		return
	}
	if err := a.store.HideRecommendation(c.Request.Context(), currentUser(c).ID, id); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) restoreRecommendation(c *gin.Context) {
	id := c.Param("id")
	if !validText(id, 160) {
		validationError(c, "id", "推荐标识无效")
		return
	}
	if err := a.store.RestoreRecommendation(c.Request.Context(), currentUser(c).ID, id); err != nil {
		a.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) listHiddenRecommendations(c *gin.Context) {
	items, err := a.store.HiddenRecommendationIDs(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		a.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (s *Server) RunNotifications(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.api.notifySubscribers(ctx); err != nil && ctx.Err() == nil {
			s.api.logger.Warn("notification refresh failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *api) notifySubscribers(ctx context.Context) error {
	users, err := a.store.NotificationSubscribers(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, id := range users {
		if err := ctx.Err(); err != nil {
			return err
		}
		profile, err := a.store.Profile(ctx, id)
		if err != nil && !store.IsMissing(err) {
			return err
		}
		if _, err := a.refreshNotifications(ctx, id, scopeOfProfile(profile), now); err != nil {
			return err
		}
	}
	return nil
}
