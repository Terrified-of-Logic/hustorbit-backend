// Package academic defines published academic data and personal input records.
package academic

import "time"

type CurriculumSummary struct {
	ID            string `json:"id"`
	College       string `json:"college"`
	Major         string `json:"major"`
	Version       string `json:"version"`
	Status        string `json:"status"`
	Coverage      string `json:"coverage"`
	EffectiveFrom int    `json:"effectiveFrom"`
	Direction     string `json:"direction,omitempty"`
	DurationYears int    `json:"durationYears,omitempty"`
	SourceURL     string `json:"sourceUrl"`
}

type Curriculum struct {
	CurriculumSummary
	File                   SourceFile          `json:"file"`
	CreditRequirements     *CreditRequirements `json:"creditRequirements,omitempty"`
	Modules                []Module            `json:"modules"`
	ElectiveGroups         []ElectiveGroup     `json:"electiveGroups"`
	Practice               []Practice          `json:"practice"`
	Substitutions          []Substitution      `json:"substitutions"`
	VerifiedAt             string              `json:"verifiedAt"`
	AdditionalRequirements []string            `json:"additionalRequirements,omitempty"`
}

// CreditRequirements records minimums in separate credit pools. A nil minimum
// means the source has not supplied a value, while zero is an explicit minimum.
type CreditRequirements struct {
	InClassMinCredits                 *float64 `json:"inClassMinCredits,omitempty"`
	ExtracurricularRequiredMinCredits *float64 `json:"extracurricularRequiredMinCredits,omitempty"`
	ExtracurricularElectiveMinCredits *float64 `json:"extracurricularElectiveMinCredits,omitempty"`
	SourcePages                       string   `json:"sourcePages,omitempty"`
}

type SourceFile struct {
	Path   string `json:"path"`
	Pages  string `json:"pages"`
	SHA256 string `json:"sha256"`
}

type Course struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Credits     float64 `json:"credits"`
	Semester    int     `json:"semester"`
	SemesterEnd int     `json:"semesterEnd,omitempty"`
}

type Module struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	RequiredCredits float64  `json:"requiredCredits"`
	Courses         []Course `json:"courses"`
	SourcePages     string   `json:"sourcePages,omitempty"`
}

type ElectiveGroup struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	MinCredits  float64         `json:"minCredits"`
	MinCourses  int             `json:"minCourses,omitempty"`
	Options     []string        `json:"options"`
	Scope       string          `json:"scope,omitempty"`
	Conditions  []ElectiveGroup `json:"conditions,omitempty"`
	Note        string          `json:"note,omitempty"`
	SourcePages string          `json:"sourcePages,omitempty"`
}

type Practice struct {
	Name        string  `json:"name"`
	Credits     float64 `json:"credits"`
	Semester    int     `json:"semester"`
	SemesterEnd int     `json:"semesterEnd,omitempty"`
}

type Substitution struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Condition string `json:"condition"`
}

type Policy struct {
	ID                 string   `json:"id"`
	College            string   `json:"college,omitempty"`
	Cohort             int      `json:"cohort,omitempty"`
	Status             string   `json:"status"`
	IncludedCategories []string `json:"includedCategories"`
	Retake             string   `json:"retake,omitempty"`
	GradeScale         string   `json:"gradeScale,omitempty"`
	TermCutoff         string   `json:"termCutoff,omitempty"`
	Precision          int      `json:"precision"`
	Clauses            []Clause `json:"clauses"`
	VerifiedAt         string   `json:"verifiedAt,omitempty"`
	FirstAcademicYears int      `json:"firstAcademicYears,omitempty"`
	Notes              []string `json:"notes,omitempty"`
}

type Clause struct {
	SourceID  string `json:"sourceId"`
	Page      int    `json:"page,omitempty"`
	Section   string `json:"section,omitempty"`
	SourceURL string `json:"sourceUrl,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

type Bundle struct {
	SchemaVersion int          `json:"schemaVersion"`
	Curricula     []Curriculum `json:"curricula"`
	Policies      []Policy     `json:"policies"`
}

type GradeInput struct {
	CourseID   string  `json:"courseId,omitempty"`
	Name       string  `json:"name"`
	Term       string  `json:"term"`
	Score      float64 `json:"score"`
	Credits    float64 `json:"credits"`
	CourseCode string  `json:"courseCode,omitempty"`
	Retake     bool    `json:"retake"`
}

type GradeRecord struct {
	GradeInput
	ID          string    `json:"id"`
	Source      string    `json:"source"`
	ConfirmedAt time.Time `json:"confirmedAt"`
}

type ScenarioInput struct {
	Name      string             `json:"name"`
	PolicyID  string             `json:"policyId,omitempty"`
	CourseIDs []string           `json:"courseIds"`
	Expected  map[string]float64 `json:"expected"`
}

type Scenario struct {
	ScenarioInput
	ID        string    `json:"id"`
	Stale     bool      `json:"stale"`
	UpdatedAt time.Time `json:"updatedAt"`
}
