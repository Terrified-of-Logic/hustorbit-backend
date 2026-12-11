package academic

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"strings"
	"time"
)

func ReadBundle(filename string) (Bundle, error) {
	file, err := os.Open(filename)
	if err != nil {
		return Bundle{}, err
	}
	defer file.Close()
	var bundle Bundle
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bundle); err != nil {
		return Bundle{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Bundle{}, fmt.Errorf("expected exactly one academic data bundle")
	}
	return bundle, bundle.Validate()
}

func (b Bundle) Validate() error {
	if b.SchemaVersion != 1 && b.SchemaVersion != 2 {
		return fmt.Errorf("unsupported schemaVersion %d: expected 1 or 2", b.SchemaVersion)
	}
	if len(b.Curricula)+len(b.Policies) == 0 {
		return fmt.Errorf("expected at least one curriculum or academic policy")
	}
	seen := make(map[string]bool)
	for _, curriculum := range b.Curricula {
		if seen[curriculum.ID] {
			return fmt.Errorf("duplicate curriculum %q", curriculum.ID)
		}
		seen[curriculum.ID] = true
		if err := curriculum.validate(b.SchemaVersion); err != nil {
			return fmt.Errorf("curriculum %q: %w", curriculum.ID, err)
		}
	}
	clear(seen)
	for _, policy := range b.Policies {
		if seen[policy.ID] || policy.ID == "general" || policy.ID == "unverified" {
			return fmt.Errorf("duplicate or reserved policy %q", policy.ID)
		}
		seen[policy.ID] = true
		if err := policy.validate(); err != nil {
			return fmt.Errorf("policy %q: %w", policy.ID, err)
		}
	}
	return nil
}

func (c Curriculum) validate(schemaVersion int) error {
	if !textValues(c.ID, c.College, c.Major, c.Version, c.Coverage, c.File.Path, c.File.Pages) ||
		c.EffectiveFrom < 1900 || c.EffectiveFrom > 9999 || !validStatus(c.Status) ||
		!validDate(c.VerifiedAt) || !webURL(c.SourceURL) {
		return fmt.Errorf("invalid identity, enrollment year, status or source")
	}
	if _, err := hex.DecodeString(c.File.SHA256); err != nil || len(c.File.SHA256) != 64 {
		return fmt.Errorf("file.sha256 must be a full SHA-256 digest")
	}
	if len(c.Modules) == 0 || c.ElectiveGroups == nil || c.Practice == nil || c.Substitutions == nil {
		return fmt.Errorf("modules and curriculum arrays must be provided")
	}
	years := c.DurationYears
	if schemaVersion == 1 {
		if c.DurationYears != 0 || c.CreditRequirements != nil {
			return fmt.Errorf("durationYears and creditRequirements require schemaVersion 2")
		}
		years = 4
	} else if years < 1 {
		return fmt.Errorf("durationYears must be a positive integer")
	}
	if credits := c.CreditRequirements; credits != nil {
		minimums := []struct {
			field string
			value *float64
		}{
			{"inClassMinCredits", credits.InClassMinCredits},
			{"totalMinCredits", credits.TotalMinCredits},
			{"extracurricularRequiredMinCredits", credits.ExtracurricularRequiredMinCredits},
			{"extracurricularElectiveMinCredits", credits.ExtracurricularElectiveMinCredits},
		}
		provided := false
		for _, minimum := range minimums {
			if minimum.value == nil {
				continue
			}
			provided = true
			if !validCredits(*minimum.value) {
				return fmt.Errorf("creditRequirements.%s must be nonnegative and finite", minimum.field)
			}
		}
		if !provided {
			return fmt.Errorf("creditRequirements must specify at least one minimum")
		}
	}
	codes := make(map[string]bool)
	ids := make(map[string]bool)
	for _, module := range c.Modules {
		if !textValues(module.ID, module.Name) || ids[module.ID] || !validCredits(module.RequiredCredits) || module.Courses == nil {
			return fmt.Errorf("invalid module %q", module.ID)
		}
		ids[module.ID] = true
		for _, course := range module.Courses {
			if (!textValues(course.Code) && (schemaVersion == 1 || !textValues(course.CourseKey))) || !textValues(course.Name) || !validCredits(course.Credits) {
				return fmt.Errorf("invalid course %q", course.Code)
			}
			unpublishedSemester := schemaVersion == 2 && course.Semester == 0 && course.SemesterEnd == 0 && course.SemesterStatus == "not_published"
			if !unpublishedSemester && !validSemesterRange(course.Semester, course.SemesterEnd, years) {
				return fmt.Errorf("course %q: invalid semester range for %d-year curriculum", course.Code, years)
			}
			if course.Code != "" {
				codes[course.Code] = true
			}
			if course.CourseKey != "" {
				codes[course.CourseKey] = true
			}
			for _, semester := range course.SemesterList {
				if semester < course.Semester || semester > max(course.Semester, course.SemesterEnd) || semester == 0 {
					return fmt.Errorf("course %q: semesterList lies outside the declared range", course.Code)
				}
			}
		}
	}
	clear(ids)
	for _, group := range c.ElectiveGroups {
		if err := group.validate(schemaVersion, codes, ids); err != nil {
			return err
		}
	}
	for _, practice := range c.Practice {
		if !textValues(practice.Name) || !validCredits(practice.Credits) {
			return fmt.Errorf("invalid practice item %q", practice.Name)
		}
		if schemaVersion == 1 && practice.SemesterEnd != 0 {
			return fmt.Errorf("practice %q: semesterEnd requires schemaVersion 2", practice.Name)
		}
		if !validSemesterRange(practice.Semester, practice.SemesterEnd, years) {
			return fmt.Errorf("practice %q: invalid semester range for %d-year curriculum", practice.Name, years)
		}
	}
	for _, substitution := range c.Substitutions {
		if !textValues(substitution.From, substitution.To) {
			return fmt.Errorf("invalid course substitution")
		}
	}
	return nil
}

func (g ElectiveGroup) validate(schemaVersion int, codes, ids map[string]bool) error {
	if !textValues(g.ID, g.Name) || ids[g.ID] || !validCredits(g.MinCredits) || g.MinCourses < 0 || g.Options == nil {
		return fmt.Errorf("invalid or duplicate elective group %q", g.ID)
	}
	if schemaVersion == 1 && (g.MinCourses != 0 || g.Scope != "" || g.Conditions != nil) {
		return fmt.Errorf("elective group %q: minCourses, scope and conditions require schemaVersion 2", g.ID)
	}
	ids[g.ID] = true
	for _, code := range append(append([]string{}, g.Options...), g.OptionKeys...) {
		if !codes[code] {
			return fmt.Errorf("elective group %q references missing course %q", g.ID, code)
		}
	}
	for _, subgroup := range g.Subgroups {
		if schemaVersion == 1 {
			return fmt.Errorf("elective group %q: subgroups require schemaVersion 2", g.ID)
		}
		if err := subgroup.validate(schemaVersion, codes, make(map[string]bool)); err != nil {
			return fmt.Errorf("elective group %q: %w", g.ID, err)
		}
	}
	for _, condition := range g.Conditions {
		if condition.MinCredits == 0 && condition.MinCourses == 0 {
			return fmt.Errorf("elective condition %q must specify a positive minimum", condition.ID)
		}
		if len(condition.Options) == 0 && !textValues(condition.Scope) {
			return fmt.Errorf("elective condition %q must specify course options or scope", condition.ID)
		}
		if err := condition.validate(schemaVersion, codes, ids); err != nil {
			return fmt.Errorf("elective group %q: %w", g.ID, err)
		}
	}
	return nil
}

func validCredits(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0)
}

func validSemesterRange(start, end, years int) bool {
	// A year has two semesters. Compare by year to avoid multiplying an input.
	return start >= 1 && (start-1)/2 < years && (end == 0 || (end >= start && (end-1)/2 < years))
}

func (p Policy) validate() error {
	if !textValues(p.ID, p.College) || p.Cohort < 1900 || p.Cohort > 9999 ||
		(!validStatus(p.Status) && p.Status != "unverified") || p.Precision < 0 || p.Precision > 10 ||
		p.FirstAcademicYears < 0 || p.FirstAcademicYears > 10 || p.IncludedCategories == nil || p.Clauses == nil {
		return fmt.Errorf("invalid identity, cohort, status or calculation scope")
	}
	if p.Status == "published" && (len(p.Clauses) == 0 || !validDate(p.VerifiedAt)) {
		return fmt.Errorf("a published policy requires verified source clauses")
	}
	if p.ReferenceThrough != 0 && (p.ReferenceThrough <= p.Cohort || p.ReferenceThrough > 9999) {
		return fmt.Errorf("referenceThrough must follow the official cohort")
	}
	for _, moduleID := range p.IncludedModuleIDs {
		if !textValues(moduleID) {
			return fmt.Errorf("includedModuleIds cannot contain blank IDs")
		}
	}
	if p.RewardSource != nil && !p.RewardSource.valid() {
		return fmt.Errorf("reward source requires a link and a page or section")
	}
	if len(p.RewardRules) != 0 && p.RewardSource == nil {
		return fmt.Errorf("reward rules need an official source")
	}
	seen := make(map[string]bool)
	for _, rule := range p.RewardRules {
		if !textValues(rule.Code, rule.Name, rule.Summary) || seen[rule.Code] {
			return fmt.Errorf("reward rules require a unique code, name and summary")
		}
		seen[rule.Code] = true
	}
	if p.TermCutoff != "" && !validDate(p.TermCutoff) {
		return fmt.Errorf("termCutoff must be a calendar date")
	}
	for label, score := range p.GradeScaleValues {
		if strings.TrimSpace(label) != label || label == "" || !validCredits(score) || score > 100 {
			return fmt.Errorf("invalid grade scale value %q", label)
		}
	}
	for _, category := range p.IncludedCategories {
		switch category {
		case "必修", "限选", "任选", "实践":
		default:
			return fmt.Errorf("unknown course category %q", category)
		}
	}
	for _, clause := range p.Clauses {
		if !clause.valid() {
			return fmt.Errorf("each clause requires a link and a page or section")
		}
	}
	return nil
}

func (clause Clause) valid() bool {
	return textValues(clause.SourceID) && webURL(clause.SourceURL) && (clause.Page >= 1 || textValues(clause.Section))
}

func textValues(values ...string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return false
		}
	}
	return true
}

func validStatus(status string) bool {
	return status == "draft" || status == "pending_review" || status == "published" || status == "expired"
}

func validDate(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}

func webURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}
