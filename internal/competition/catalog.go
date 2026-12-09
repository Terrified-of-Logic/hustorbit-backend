// Package competition defines the curated competition data and registration rules.
package competition

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Edition struct {
	SchemaVersion     int           `json:"schema_version"`
	ID                string        `json:"edition_id"`
	CompetitionID     string        `json:"competition_id"`
	Name              string        `json:"name"`
	Label             string        `json:"edition"`
	Level             string        `json:"level"`
	PublicationStatus string        `json:"publication_status"`
	VerifiedOn        string        `json:"verified_on"`
	Description       string        `json:"description"`
	Eligibility       string        `json:"eligibility"`
	TeamMode          string        `json:"team_mode"`
	Aliases           []string      `json:"aliases"`
	Organizers        []string      `json:"organizers"`
	Topics            []string      `json:"topics"`
	Tracks            []Track       `json:"tracks"`
	Sources           []Source      `json:"sources"`
	Windows           []Window      `json:"windows"`
	Recognitions      []Recognition `json:"recognitions,omitempty"`
	Awards            []Award       `json:"awards,omitempty"`
	EditionYear       int           `json:"edition_year,omitempty"`
	Category          string        `json:"category,omitempty"`
	EligibleGrades    []string      `json:"eligible_grades,omitempty"`
	EventStart        string        `json:"event_start,omitempty"`
	EventEnd          string        `json:"event_end,omitempty"`
	PrepWeeks         *int          `json:"prep_weeks,omitempty"`
}

type Track struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Source struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Publisher   string `json:"publisher"`
	URL         string `json:"url"`
	PublishedOn string `json:"published_on,omitempty"`
}

type Window struct {
	ID               string `json:"id"`
	Stage            string `json:"stage"`
	Scope            string `json:"scope"`
	TrackID          string `json:"track_id,omitempty"`
	Entry            bool   `json:"entry"`
	Verification     string `json:"verification"`
	OpensAt          string `json:"opens_at,omitempty"`
	ClosesAt         string `json:"closes_at,omitempty"`
	DeadlineNote     string `json:"deadline_note,omitempty"`
	RegistrationURL  string `json:"registration_url,omitempty"`
	RegistrationNote string `json:"registration_note,omitempty"`
	SourceID         string `json:"source_id"`
	Kind             string `json:"kind,omitempty"`
}

type Award struct {
	Name     string `json:"name"`
	TrackID  string `json:"track_id,omitempty"`
	SourceID string `json:"source_id"`
	Team     string `json:"team,omitempty"`
}

type Recognition struct {
	ID                    string            `json:"id"`
	College               string            `json:"college"`
	Majors                []string          `json:"majors,omitempty"`
	Cohort                int               `json:"cohort"`
	Track                 string            `json:"track,omitempty"`
	AwardLevel            string            `json:"awardLevel,omitempty"`
	MemberOrder           string            `json:"memberOrder,omitempty"`
	Score                 *float64          `json:"score,omitempty"`
	Cap                   *float64          `json:"cap,omitempty"`
	Status                string            `json:"status"`
	Conditions            []string          `json:"conditions,omitempty"`
	MutuallyExclusiveWith []string          `json:"mutuallyExclusiveWith,omitempty"`
	Clause                RecognitionClause `json:"clause"`
	PublishedYear         int               `json:"publishedYear"`
}

type RecognitionClause struct {
	SourceID  string `json:"sourceId"`
	Section   string `json:"section,omitempty"`
	Page      int    `json:"page,omitempty"`
	Quote     string `json:"quote,omitempty"`
	SourceURL string `json:"sourceUrl"`
}

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func ReadDirectory(dir string) ([]Edition, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	editions := make([]Edition, 0)
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" || file.IsDir() {
			continue
		}
		edition, err := readEdition(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.Name(), err)
		}
		if file.Name() != edition.ID+".json" {
			return nil, fmt.Errorf("%s: filename must match edition_id %q", file.Name(), edition.ID)
		}
		editions = append(editions, edition)
	}
	if len(editions) == 0 {
		return nil, fmt.Errorf("%s contains no competition JSON files", dir)
	}
	return editions, nil
}

func readEdition(path string) (Edition, error) {
	var edition Edition
	file, err := os.Open(path)
	if err != nil {
		return edition, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&edition); err != nil {
		return edition, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return edition, fmt.Errorf("expected exactly one JSON object")
	}
	return edition, edition.validate()
}

func (e Edition) validate() error {
	switch {
	case e.SchemaVersion != 1:
		return fmt.Errorf("unsupported schema_version %d", e.SchemaVersion)
	case !slug.MatchString(e.ID) || !slug.MatchString(e.CompetitionID):
		return fmt.Errorf("edition_id and competition_id must be lowercase slugs")
	case strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Label) == "":
		return fmt.Errorf("name and edition are required")
	case !ValidLevel(e.Level):
		return fmt.Errorf("unsupported level %q", e.Level)
	case !ValidTeamMode(e.TeamMode):
		return fmt.Errorf("unsupported team_mode %q", e.TeamMode)
	case e.PublicationStatus != "published" && e.PublicationStatus != "cancelled" && e.PublicationStatus != "withdrawn":
		return fmt.Errorf("unsupported publication_status %q", e.PublicationStatus)
	case !validDate(e.VerifiedOn):
		return fmt.Errorf("verified_on must be a date in YYYY-MM-DD format")
	case len(e.Sources) == 0:
		return fmt.Errorf("at least one official source is required")
	case e.EventStart != "" && !validDate(e.EventStart):
		return fmt.Errorf("event_start must be a date in YYYY-MM-DD format")
	case e.EventEnd != "" && (!validDate(e.EventEnd) || e.EventEnd < e.EventStart):
		return fmt.Errorf("event_end must be a date at or after event_start")
	case e.EditionYear < 0 || e.EditionYear > 9999 || (e.PrepWeeks != nil && *e.PrepWeeks < 0):
		return fmt.Errorf("invalid edition_year or prep_weeks")
	}
	for _, grade := range e.EligibleGrades {
		switch grade {
		case "大一", "大二", "大三", "大四":
		default:
			return fmt.Errorf("unsupported eligible grade %q", grade)
		}
	}

	sources := make(map[string]bool, len(e.Sources))
	for _, source := range e.Sources {
		if !slug.MatchString(source.ID) || sources[source.ID] || !webURL(source.URL) ||
			strings.TrimSpace(source.Title) == "" || strings.TrimSpace(source.Publisher) == "" {
			return fmt.Errorf("source %q must have a unique ID, a title, a publisher and an HTTP(S) URL", source.ID)
		}
		if source.PublishedOn != "" && (!validDate(source.PublishedOn) || source.PublishedOn > e.VerifiedOn) {
			return fmt.Errorf("source %q has an invalid publication date", source.ID)
		}
		sources[source.ID] = true
	}
	recognitions := make(map[string]bool, len(e.Recognitions))
	for _, rule := range e.Recognitions {
		if !slug.MatchString(rule.ID) || recognitions[rule.ID] || strings.TrimSpace(rule.College) == "" ||
			rule.Cohort < 1900 || rule.Cohort > 9999 || rule.PublishedYear < 1900 ||
			rule.PublishedYear > rule.Cohort || rule.Clause.Page < 0 ||
			!sources[rule.Clause.SourceID] || rule.Clause.SourceURL != "" ||
			(rule.Clause.Section == "" && rule.Clause.Page == 0 && rule.Clause.Quote == "") {
			return fmt.Errorf("recognition %q needs a unique ID, scoped cohort and cited clause", rule.ID)
		}
		switch rule.Status {
		case "listed", "applicable", "excluded", "unverified":
		default:
			return fmt.Errorf("recognition %q has unsupported status %q", rule.ID, rule.Status)
		}
		recognitions[rule.ID] = true
	}
	tracks := make(map[string]bool, len(e.Tracks))
	for _, track := range e.Tracks {
		if !slug.MatchString(track.ID) || tracks[track.ID] || strings.TrimSpace(track.Name) == "" {
			return fmt.Errorf("track %q must have a unique ID and a name", track.ID)
		}
		tracks[track.ID] = true
	}
	windows := make(map[string]bool, len(e.Windows))
	for _, window := range e.Windows {
		if !slug.MatchString(window.ID) || windows[window.ID] {
			return fmt.Errorf("window %q must have a unique ID", window.ID)
		}
		if !sources[window.SourceID] || (window.TrackID != "" && !tracks[window.TrackID]) {
			return fmt.Errorf("window %q references an unknown source or track", window.ID)
		}
		if err := window.validate(); err != nil {
			return fmt.Errorf("window %q: %w", window.ID, err)
		}
		windows[window.ID] = true
	}
	for _, award := range e.Awards {
		if strings.TrimSpace(award.Name) == "" || !sources[award.SourceID] || (award.TrackID != "" && !tracks[award.TrackID]) {
			return fmt.Errorf("award %q must have a name and reference a known source and, if applicable, track", award.Name)
		}
	}
	return nil
}

func (w Window) validate() error {
	switch w.Kind {
	case "", "internal_registration", "team_deadline", "submission", "event":
	default:
		return fmt.Errorf("unsupported node kind %q", w.Kind)
	}
	if strings.TrimSpace(w.Stage) == "" || (!ValidLevel(w.Scope) && w.Scope != "regional") {
		return fmt.Errorf("stage and valid scope are required")
	}
	if w.Verification != "verified" && w.Verification != "unconfirmed" && w.Verification != "conflict" {
		return fmt.Errorf("unsupported verification %q", w.Verification)
	}
	if w.RegistrationURL != "" && !webURL(w.RegistrationURL) {
		return fmt.Errorf("registration_url must be an HTTP(S) URL")
	}
	start, err := boundary(w.OpensAt, false)
	if err != nil {
		return fmt.Errorf("invalid opens_at %q", w.OpensAt)
	}
	end, err := boundary(w.ClosesAt, true)
	if err != nil {
		return fmt.Errorf("invalid closes_at %q", w.ClosesAt)
	}
	if !start.IsZero() && !end.IsZero() && !start.Before(end) {
		return fmt.Errorf("opens_at must be before the cutoff")
	}
	return nil
}

func ValidLevel(value string) bool {
	return value == "campus" || value == "provincial" || value == "national" || value == "international"
}

func ValidTeamMode(value string) bool {
	return value == "individual" || value == "team" || value == "either" || value == "unknown"
}

func validDate(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}

func webURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}
