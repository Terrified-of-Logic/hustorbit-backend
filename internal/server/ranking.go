package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/recommend"
	"hustorbit-backend/internal/store"
)

// ranking carries everything the shared ranking needs for one request.
type ranking struct {
	personalized bool
	student      recommend.Student
	scope        recognitionScope
}

// newRanking loads the ranking inputs for one user. With personalization off
// nothing is scored and every competition keeps its catalog fields only.
func (a *api) newRanking(ctx context.Context, userID int64, profile store.Profile, scope recognitionScope, now time.Time) (ranking, error) {
	settings, err := a.store.AISettings(ctx, userID)
	if err != nil {
		return ranking{}, err
	}
	if !settings.Personalization {
		return ranking{}, nil
	}
	grade := ""
	if shown := profileOf(profile); shown != nil {
		grade = shown.Grade
	}
	hours, err := a.store.EffectiveWeeklyHours(ctx, userID, now)
	if err != nil {
		return ranking{}, err
	}
	if scope.policy == nil {
		scope.policy, err = a.store.ApplicablePolicy(ctx, scope.college, scope.cohort)
		if err != nil {
			return ranking{}, err
		}
	}
	return ranking{personalized: true, student: rankingStudent(profile, grade, hours), scope: scope}, nil
}

// rankingFor returns the ranking for the request's signed-in user. A public
// request has no session user and gets the zero ranking.
func (a *api) rankingFor(c *gin.Context, now time.Time) (ranking, error) {
	value, ok := c.Get(sessionUser)
	if !ok {
		return ranking{}, nil
	}
	user := value.(store.User)
	profile, err := a.store.Profile(c.Request.Context(), user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ranking{}, err
	}
	return a.newRanking(c.Request.Context(), user.ID, profile, scopeOfProfile(profile), now)
}

// apply scores one edition and writes the ranking fields onto its item. The
// zero ranking leaves the item untouched.
func (r ranking) apply(edition competition.Edition, item *competitionItem, now time.Time) recommend.Result {
	if !r.personalized {
		return recommend.Result{}
	}
	ranked := recommend.Rank(r.student, rankingCompetition(edition, *item, r.scope, now))
	eligible, fit := ranked.Eligible, ranked.Fit
	item.Eligible, item.Fit, item.Reason, item.Unknowns = &eligible, &fit, ranked.Reason, ranked.Unknowns
	return ranked
}

// rankingStudent maps the stored profile onto the shared ranking input. A nil
// hours pointer means the profile does not state a weekly commitment.
func rankingStudent(profile store.Profile, grade string, hours *float64) recommend.Student {
	return recommend.Student{
		Grade:               grade,
		Interests:           profile.Interests,
		WeeklyHours:         hours,
		TeamPreference:      profile.TeamPreference,
		WantsRecommendation: profile.WantsPostgraduateRecommendation,
	}
}

// rankingCompetition maps a published edition onto the shared ranking input.
// Unverified catalog fields stay empty so the ranking reports them as unknown.
func rankingCompetition(edition competition.Edition, item competitionItem, scope recognitionScope, now time.Time) recommend.Competition {
	return recommend.Competition{
		Topics:         edition.Topics,
		EligibleGrades: edition.EligibleGrades,
		TeamMode:       edition.TeamMode,
		PrepWeeks:      edition.PrepWeeks,
		DaysToDeadline: daysUntil(item.RegistrationEnd, now),
		Recognition:    recognitionStatus(edition, scope),
	}
}

// recognitionStatus reports the strongest applicable rule for the student's
// college and cohort: listed or applicable first, then excluded. An empty
// string means nothing is verified for this scope.
func recognitionStatus(edition competition.Edition, scope recognitionScope) string {
	if scope.college == "" || scope.cohort == 0 {
		return ""
	}
	status := ""
	for _, item := range recognitionItems(edition, scope, false) {
		switch item.Status {
		case "listed", "applicable":
			return item.Status
		case "excluded":
			status = "excluded"
		}
	}
	return status
}

// daysUntil counts Beijing calendar days from today to a YYYY-MM-DD date.
// A nil date, or one that does not parse, is unannounced.
func daysUntil(date *string, now time.Time) *int {
	if date == nil {
		return nil
	}
	deadline, err := time.ParseInLocation(time.DateOnly, *date, beijing)
	if err != nil {
		return nil
	}
	today := now.In(beijing).Format(time.DateOnly)
	start, err := time.ParseInLocation(time.DateOnly, today, beijing)
	if err != nil {
		return nil
	}
	days := int(deadline.Sub(start).Hours() / 24)
	return &days
}
