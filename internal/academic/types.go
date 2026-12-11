// Package academic defines published academic data and personal input records.
package academic

import (
	"encoding/json"
	"time"
)

type CurriculumSummary struct {
	ID                 string  `json:"id"`
	College            string  `json:"college"`
	Major              string  `json:"major"`
	Version            string  `json:"version"`
	Status             string  `json:"status"`
	Coverage           string  `json:"coverage"`
	EffectiveFrom      int     `json:"effectiveFrom"`
	Direction          string  `json:"direction,omitempty"`
	DurationYears      int     `json:"durationYears,omitempty"`
	SourceURL          string  `json:"sourceUrl"`
	MajorCode          *string `json:"majorCode,omitempty"`
	MajorCodeStatus    string  `json:"majorCodeStatus,omitempty"`
	ProgramTitle       string  `json:"programTitle,omitempty"`
	MaxSemester        int     `json:"maxSemester,omitempty"`
	UndergraduateYears int     `json:"undergraduateYears,omitempty"`
	MaxDurationYears   *int    `json:"maxDurationYears,omitempty"`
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
	Degree                 string              `json:"degree,omitempty"`
	Degrees                []string            `json:"degrees,omitempty"`
	DegreeLevel            string              `json:"degreeLevel,omitempty"`
	Source                 json.RawMessage     `json:"source,omitempty"`
	KeyPages               json.RawMessage     `json:"keyPages,omitempty"`
	Extracurricular        *Extracurricular    `json:"extracurricular,omitempty"`
	RecognitionRules       json.RawMessage     `json:"recognitionRules,omitempty"`
	CrossCheck             json.RawMessage     `json:"crossCheck,omitempty"`
	Review                 json.RawMessage     `json:"review,omitempty"`
}

type Extracurricular struct {
	Activities              json.RawMessage `json:"activities,omitempty"`
	Notes                   json.RawMessage `json:"notes,omitempty"`
	RequiredCredits         float64         `json:"requiredCredits"`
	ElectiveMinCredits      float64         `json:"electiveMinCredits"`
	UnparsedRequiredCredits float64         `json:"unparsedRequiredCredits"`
	RequiredCourses         json.RawMessage `json:"requiredCourses,omitempty"`
	ActivityLines           json.RawMessage `json:"activityLines,omitempty"`
	SourcePages             string          `json:"sourcePages,omitempty"`
	SourcePageRefs          json.RawMessage `json:"sourcePageRefs,omitempty"`
}

// CreditRequirements records minimums in separate credit pools. A nil minimum
// means the source has not supplied a value, while zero is an explicit minimum.
type CreditRequirements struct {
	InClassMinCredits                 *float64        `json:"inClassMinCredits,omitempty"`
	ExtracurricularRequiredMinCredits *float64        `json:"extracurricularRequiredMinCredits,omitempty"`
	ExtracurricularElectiveMinCredits *float64        `json:"extracurricularElectiveMinCredits,omitempty"`
	SourcePages                       string          `json:"sourcePages,omitempty"`
	TotalMinCredits                   *float64        `json:"totalMinCredits,omitempty"`
	TotalSource                       string          `json:"totalSource,omitempty"`
	SourcePageRefs                    json.RawMessage `json:"sourcePageRefs,omitempty"`
	Variants                          json.RawMessage `json:"variants,omitempty"`
	Accounting                        json.RawMessage `json:"accounting,omitempty"`
}

type SourceFile struct {
	Path   string `json:"path"`
	Pages  string `json:"pages"`
	SHA256 string `json:"sha256"`
}

type Course struct {
	Code            string          `json:"code"`
	Name            string          `json:"name"`
	Credits         float64         `json:"credits"`
	Semester        int             `json:"semester"`
	SemesterEnd     int             `json:"semesterEnd,omitempty"`
	SemesterList    []int           `json:"semesterList,omitempty"`
	SemesterStatus  string          `json:"semesterStatus,omitempty"`
	SemesterSource  string          `json:"semesterSource,omitempty"`
	Nature          string          `json:"nature,omitempty"`
	CourseKey       string          `json:"courseKey,omitempty"`
	CodeStatus      string          `json:"codeStatus,omitempty"`
	Hours           []string        `json:"hours,omitempty"`
	CodeConflict    bool            `json:"codeConflict,omitempty"`
	NameNote        string          `json:"nameNote,omitempty"`
	CrossListed     bool            `json:"crossListed,omitempty"`
	PrimaryModuleID string          `json:"primaryModuleId,omitempty"`
	SourcePageRefs  json.RawMessage `json:"sourcePageRefs,omitempty"`
}

type Module struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	RequiredCredits    float64         `json:"requiredCredits"`
	Courses            []Course        `json:"courses"`
	SourcePages        string          `json:"sourcePages,omitempty"`
	SourcePageRefs     json.RawMessage `json:"sourcePageRefs,omitempty"`
	RequirementType    string          `json:"requirementType,omitempty"`
	ElectiveMinCredits *float64        `json:"electiveMinCredits,omitempty"`
	TotalMinCredits    *float64        `json:"totalMinCredits,omitempty"`
	CreditSource       string          `json:"creditSource,omitempty"`
}

type ElectiveGroup struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	MinCredits     float64         `json:"minCredits"`
	MinCourses     int             `json:"minCourses,omitempty"`
	Options        []string        `json:"options"`
	Scope          string          `json:"scope,omitempty"`
	Conditions     []ElectiveGroup `json:"conditions,omitempty"`
	Note           string          `json:"note,omitempty"`
	SourcePages    string          `json:"sourcePages,omitempty"`
	SourcePageRefs json.RawMessage `json:"sourcePageRefs,omitempty"`
	OptionKeys     []string        `json:"optionKeys,omitempty"`
	Subgroups      []ElectiveGroup `json:"subgroups,omitempty"`
	Constraints    json.RawMessage `json:"constraints,omitempty"`
}

type Practice struct {
	Name           string          `json:"name"`
	Credits        float64         `json:"credits"`
	Semester       int             `json:"semester"`
	SemesterEnd    int             `json:"semesterEnd,omitempty"`
	Code           string          `json:"code,omitempty"`
	CourseKey      string          `json:"courseKey,omitempty"`
	ModuleID       string          `json:"moduleId,omitempty"`
	Nature         string          `json:"nature,omitempty"`
	SourcePageRefs json.RawMessage `json:"sourcePageRefs,omitempty"`
}

type Substitution struct {
	From           string          `json:"from"`
	To             string          `json:"to"`
	Condition      string          `json:"condition"`
	SourcePageRefs json.RawMessage `json:"sourcePageRefs,omitempty"`
}

type RewardRule struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	Summary       string `json:"summary"`
	CompetitionID string `json:"competitionId,omitempty"`
}

type Policy struct {
	ID                 string             `json:"id"`
	College            string             `json:"college,omitempty"`
	Cohort             int                `json:"cohort,omitempty"`
	ReferenceThrough   int                `json:"referenceThrough,omitempty"`
	Status             string             `json:"status"`
	IncludedCategories []string           `json:"includedCategories"`
	IncludedModuleIDs  []string           `json:"includedModuleIds,omitempty"`
	Retake             string             `json:"retake,omitempty"`
	GradeScale         string             `json:"gradeScale,omitempty"`
	GradeScaleValues   map[string]float64 `json:"gradeScaleValues,omitempty"`
	TermCutoff         string             `json:"termCutoff,omitempty"`
	Precision          int                `json:"precision"`
	Clauses            []Clause           `json:"clauses"`
	RewardSource       *Clause            `json:"rewardSource,omitempty"`
	RewardNotes        []string           `json:"rewardNotes,omitempty"`
	RewardRules        []RewardRule       `json:"rewardRules,omitempty"`
	VerifiedAt         string             `json:"verifiedAt,omitempty"`
	FirstAcademicYears int                `json:"firstAcademicYears,omitempty"`
	Notes              []string           `json:"notes,omitempty"`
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
	Instructor string  `json:"instructor,omitempty"`
	GradeLabel string  `json:"gradeLabel,omitempty"`
	GradedOn   string  `json:"gradedOn,omitempty"`
	CourseID   string  `json:"courseId,omitempty"`
	Name       string  `json:"name"`
	Term       string  `json:"term"`
	Score      float64 `json:"score"`
	Credits    float64 `json:"credits"`
	CourseCode string  `json:"courseCode,omitempty"`
	Retake     bool    `json:"retake"`
	Category   string  `json:"category,omitempty"`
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
