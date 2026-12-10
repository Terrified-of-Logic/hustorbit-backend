package server

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/competition"
	"hustorbit-backend/internal/store"
)

const competitionPageSize = 20

var editionYearPattern = regexp.MustCompile(`(?:19|20)[0-9]{2}`)
var cursorIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type competitionItem struct {
	Recognized           bool     `json:"recognized,omitempty"`
	Status               string   `json:"status"`
	EntryURL             string   `json:"entryUrl,omitempty"`
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Edition              int      `json:"edition"`
	Level                string   `json:"level"`
	Category             string   `json:"category"`
	Organizer            string   `json:"organizer"`
	RegistrationStart    *string  `json:"registrationStart"`
	RegistrationEnd      *string  `json:"registrationEnd"`
	DeadlineTime         *string  `json:"deadlineTime"`
	EventStart           *string  `json:"eventStart"`
	EventEnd             *string  `json:"eventEnd"`
	EligibleGrades       []string `json:"eligibleGrades"`
	TeamMode             string   `json:"teamMode"`
	TeamModeKnown        bool     `json:"teamModeKnown"`
	HasInternalSelection bool     `json:"hasInternalSelection"`
	InternalDeadline     *string  `json:"internalDeadline"`
	Direction            []string `json:"direction"`
	PrepWeeks            *int     `json:"prepWeeks,omitempty"`
	CrawledAt            string   `json:"crawledAt"`
}

type competitionGroup struct {
	Status string            `json:"status"`
	Label  string            `json:"label"`
	Items  []competitionItem `json:"items"`
}

func (a *api) listCompetitions(c *gin.Context) {
	scope, ok := a.recognitionScope(c)
	if !ok {
		return
	}
	groups := []competitionGroup{
		{Status: "open", Label: "报名中", Items: []competitionItem{}},
		{Status: "upcoming", Label: "本学期即将开始", Items: []competitionItem{}},
		{Status: "unannounced", Label: "报名时间待公布", Items: []competitionItem{}},
		{Status: "closed", Label: "其他", Items: []competitionItem{}},
	}
	status := c.Query("status")
	if status != "" && !slices.ContainsFunc(groups, func(group competitionGroup) bool { return group.Status == status }) {
		validationError(c, "status", "报名状态不合法")
		return
	}
	var after string
	if cursor := c.Query("cursor"); cursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || !cursorIDPattern.Match(decoded) {
			validationError(c, "cursor", "分页游标不合法")
			return
		}
		after = string(decoded)
	}

	editions, err := a.store.Competitions(c.Request.Context())
	if err != nil {
		a.fail(c, err)
		return
	}
	slices.SortFunc(editions, func(left, right store.PublishedCompetition) int {
		return strings.Compare(left.ID, right.ID)
	})
	now := time.Now()
	keyword := strings.ToLower(strings.TrimSpace(c.Query("q")))
	direction, grade := c.Query("direction"), c.Query("grade")
	level, team, recognition := c.Query("level"), c.Query("teamMode"), c.Query("recognition")
	var nextCursor *string
	var lastID string
	count := 0
	for _, edition := range editions {
		if edition.ID <= after || !matchesCompetitionKeyword(edition.Edition, keyword) {
			continue
		}
		item, visible := toCompetitionItem(edition.Edition, now)
		rules := []recognitionItem{}
		if scope.college != "" && scope.cohort != 0 {
			rules = recognitionItems(edition.Edition, scope, false)
		}
		item.Recognized = listedRecognition(rules)
		if !visible || (level != "" && item.Level != level) ||
			(team != "" && (!item.TeamModeKnown || item.TeamMode != team)) ||
			(direction != "" && !slices.Contains(item.Direction, direction)) ||
			(grade != "" && !slices.Contains(item.EligibleGrades, grade)) ||
			!matchesRecognition(rules, recognition) {
			continue
		}
		group := competitionGroupIndex(edition.Edition, now)
		if status != "" && status != groups[group].Status {
			continue
		}
		if count == competitionPageSize {
			cursor := base64.RawURLEncoding.EncodeToString([]byte(lastID))
			nextCursor = &cursor
			break
		}
		groups[group].Items = append(groups[group].Items, item)
		lastID = edition.ID
		count++
	}
	c.JSON(http.StatusOK, gin.H{"asOf": now.In(beijing).Format(time.DateOnly), "groups": groups, "nextCursor": nextCursor})
}

func competitionGroupIndex(edition competition.Edition, now time.Time) int {
	status, _ := edition.Registration(now)
	switch status {
	case competition.Open:
		return 0
	case competition.Upcoming:
		return 1
	case competition.Closed, competition.Cancelled:
		return 3
	default:
		return 2
	}
}

func matchesCompetitionKeyword(edition competition.Edition, query string) bool {
	for _, fields := range [][]string{{edition.Name, edition.Label}, edition.Aliases, edition.Topics, edition.Organizers} {
		for _, field := range fields {
			if strings.Contains(strings.ToLower(field), query) {
				return true
			}
		}
	}
	return false
}

func toCompetitionItem(edition competition.Edition, now time.Time) (competitionItem, bool) {
	level := map[string]string{"international": "国际级", "national": "国家级", "provincial": "省级", "campus": "校级"}[edition.Level]
	year := editionYear(edition)
	if level == "" || year == 0 {
		return competitionItem{}, false
	}
	team := map[string]string{"individual": "solo", "team": "team", "either": "both"}[edition.TeamMode]
	teamKnown := team != ""
	if !teamKnown {
		team = "both"
	}
	entry, _ := edition.EntryWindow(now, "")
	campus, hasCampus := edition.EntryWindow(now, "campus")
	hasSelection := hasCampus && edition.Level != "campus"
	var internal *string
	if hasSelection {
		internal, _ = registrationDate(campus.ClosesAt, true)
	}
	start, _ := registrationDate(entry.OpensAt, false)
	end, deadline := registrationDate(entry.ClosesAt, true)
	return competitionItem{
		ID: edition.ID, Name: edition.Name, Edition: year, Level: level,
		Status:   [...]string{"open", "upcoming", "unannounced", "closed"}[competitionGroupIndex(edition, now)],
		EntryURL: entry.RegistrationURL,
		Category: edition.Category, Organizer: strings.Join(edition.Organizers, "、"),
		RegistrationStart: start, RegistrationEnd: end, DeadlineTime: deadline,
		EventStart: knownString(edition.EventStart), EventEnd: knownString(edition.EventEnd),
		EligibleGrades: listOrEmpty(edition.EligibleGrades), TeamMode: team, TeamModeKnown: teamKnown,
		HasInternalSelection: hasSelection, InternalDeadline: internal,
		Direction: listOrEmpty(edition.Topics), PrepWeeks: edition.PrepWeeks, CrawledAt: edition.VerifiedOn,
	}, true
}

func editionYear(edition competition.Edition) int {
	if edition.EditionYear != 0 {
		return edition.EditionYear
	}
	for _, value := range []string{edition.Label, edition.ID} {
		years := editionYearPattern.FindAllString(value, -1)
		if len(years) > 0 {
			year, _ := strconv.Atoi(years[len(years)-1])
			return year
		}
	}
	return 0
}

func knownString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func registrationDate(value string, cutoff bool) (date, precise *string) {
	if len(value) == len(time.DateOnly) {
		return &value, nil
	}
	instant, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, nil
	}
	instant = instant.In(beijing)
	display := instant
	if cutoff {
		// Midnight is an exclusive cutoff for the previous calendar day.
		display = display.Add(-time.Nanosecond)
	}
	day, exact := display.Format(time.DateOnly), instant.Format(time.RFC3339)
	return &day, &exact
}

type competitionNode struct {
	Kind     string  `json:"kind"`
	Label    string  `json:"label"`
	Date     *string `json:"date"`
	SourceID string  `json:"sourceId"`
}

type competitionSource struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Publisher   string `json:"publisher"`
	URL         string `json:"url"`
	PublishedAt string `json:"publishedAt,omitempty"`
	VerifiedAt  string `json:"verifiedAt"`
}

type competitionResult struct {
	Edition int    `json:"edition"`
	Award   string `json:"award"`
	Track   string `json:"track,omitempty"`
	Team    string `json:"team,omitempty"`
	URL     string `json:"url"`
}

func (a *api) getCompetition(c *gin.Context) {
	id := c.Param("id")
	family, err := a.store.CompetitionFamily(c.Request.Context(), id)
	if err != nil {
		a.fail(c, err)
		return
	}
	for _, record := range family {
		if record.ID != id {
			continue
		}
		item, visible := toCompetitionItem(record.Edition, time.Now())
		if visible {
			c.JSON(http.StatusOK, struct {
				competitionItem
				Description string              `json:"description"`
				Eligibility string              `json:"eligibility"`
				Nodes       []competitionNode   `json:"nodes"`
				Sources     []competitionSource `json:"sources"`
				Results     []competitionResult `json:"results"`
			}{item, record.Description, record.Eligibility, competitionNodes(record.Edition), competitionSources(record.Edition), competitionResults(family)})
			return
		}
	}
	respondError(c, http.StatusNotFound, "NOT_FOUND", "赛事不存在")
}

func competitionNodes(edition competition.Edition) []competitionNode {
	official := edition.OfficialNodes()
	nodes := make([]competitionNode, 0, len(official))
	for _, node := range official {
		nodes = append(nodes, competitionNode{
			Kind: node.Kind, Label: node.Label, Date: officialNodeDate(node), SourceID: node.SourceID,
		})
	}
	return nodes
}

func officialNodeDate(node competition.OfficialNode) *string {
	if node.Verification != "verified" {
		return nil
	}
	if node.Kind == "event" && node.OpensAt != "" {
		date, _ := registrationDate(node.OpensAt, false)
		return date
	}
	date, _ := registrationDate(node.ClosesAt, true)
	return date
}

func competitionSources(edition competition.Edition) []competitionSource {
	sources := make([]competitionSource, 0, len(edition.Sources))
	for _, source := range edition.Sources {
		sources = append(sources, competitionSource{ID: source.ID, Title: source.Title, Publisher: source.Publisher,
			URL: source.URL, PublishedAt: source.PublishedOn, VerifiedAt: edition.VerifiedOn})
	}
	return sources
}

func competitionResults(family []store.PublishedCompetition) []competitionResult {
	results := make([]competitionResult, 0)
	for _, record := range family {
		year := editionYear(record.Edition)
		if year == 0 {
			continue
		}
		for _, award := range record.Awards {
			result := competitionResult{Edition: year, Award: award.Name, Team: award.Team}
			for _, track := range record.Tracks {
				if track.ID == award.TrackID {
					result.Track = track.Name
				}
			}
			for _, source := range record.Sources {
				if source.ID == award.SourceID {
					result.URL = source.URL
				}
			}
			results = append(results, result)
		}
	}
	slices.SortStableFunc(results, func(left, right competitionResult) int { return right.Edition - left.Edition })
	return results
}
