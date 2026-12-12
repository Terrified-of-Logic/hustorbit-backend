package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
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
		return ranking{scope: scope}, nil
	}
	grade := ""
	if shown := profileOf(profile); shown != nil {
		grade = shown.Grade
	}
	hours, err := a.store.EffectiveWeeklyHours(ctx, userID, now)
	if err != nil {
		return ranking{}, err
	}

	student := rankingStudent(profile, grade, hours)
	if err := a.addAcademicBackground(ctx, userID, settings.Consent, &student); err != nil {
		return ranking{}, err
	}
	return ranking{personalized: true, student: student, scope: scope}, nil
}

func (a *api) addAcademicBackground(ctx context.Context, userID int64, consent store.AIConsent, student *recommend.Student) error {
	if consent.ShareCourses {
		courses, err := a.store.ManualCourses(ctx, userID)
		if err != nil {
			return err
		}
		for _, course := range courses {
			student.Background.Add(course.Name, .78)
		}
		refs, err := a.store.BingyanCourses(ctx, store.BingyanBinding{UserID: userID})
		if err != nil {
			return err
		}
		for _, course := range refs {
			student.Background.Add(course.Name, .78)
		}
	}
	if consent.ShareGrades {
		grades, err := a.store.Grades(ctx, userID)
		if err != nil {
			return err
		}
		for _, g := range grades {
			if g.Score >= 60 {
				student.Background.Add(g.Name, .8+.2*min(1, (g.Score-60)/40))
			}
		}
	}
	return nil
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
	scope := scopeOfProfile(profile)
	scope.policy, err = a.store.ApplicablePolicy(c.Request.Context(), scope.college, scope.cohort)
	if err != nil {
		return ranking{}, err
	}
	return a.newRanking(c.Request.Context(), user.ID, profile, scope, now)
}

// apply scores one edition and writes the ranking fields onto its item. The
// zero ranking leaves the item untouched.
func (r ranking) apply(edition competition.Edition, item *competitionItem, recognition string, now time.Time) recommend.Result {
	if !r.personalized {
		return recommend.Result{}
	}
	ranked := recommend.Rank(r.student, rankingCompetition(edition, *item, recognition, now))
	eligible, fit := ranked.Eligible, ranked.Fit
	if eligible {
		item.FitCoverage = &ranked.Coverage
	}
	item.Eligible, item.Fit, item.Reason, item.Unknowns = &eligible, &fit, ranked.Reason, ranked.Unknowns
	return ranked
}

// rankingStudent maps the stored profile onto the shared ranking input. A nil
// hours pointer means the profile does not state a weekly commitment.
func rankingStudent(profile store.Profile, grade string, hours *float64) recommend.Student {
	student := recommend.Student{
		Major:               profile.Major,
		Grade:               grade,
		Interests:           profile.Interests,
		WeeklyHours:         hours,
		TeamPreference:      profile.TeamPreference,
		WantsRecommendation: profile.WantsPostgraduateRecommendation,
	}
	student.Prepare()
	if exp := profile.CompetitionExperience; !strings.Contains(exp, "没") && !strings.Contains(exp, "未参加") && !strings.HasPrefix(exp, "无") {
		student.Background.Add(exp, 1)
	}
	return student
}

// rankingCompetition maps a published edition onto the shared ranking input.
// Unverified catalog fields stay empty so the ranking reports them as unknown.
func rankingCompetition(edition competition.Edition, item competitionItem, recognition string, now time.Time) recommend.Competition {
	titles := []string{edition.Name}
	titles = append(titles, edition.Aliases...)
	for _, track := range edition.Tracks {
		titles = append(titles, track.Name)
	}
	return recommend.Competition{
		Title:          strings.Join(titles, "|"),
		Description:    edition.Description,
		Topics:         edition.Topics,
		EligibleGrades: edition.EligibleGrades,
		TeamMode:       edition.TeamMode,
		PrepWeeks:      edition.PrepWeeks,
		DaysToDeadline: daysUntil(item.RegistrationEnd, now),
		Recognition:    recognition,
	}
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
