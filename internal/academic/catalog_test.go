package academic

import (
	"strings"
	"testing"
)

func TestCurriculumV2Validation(t *testing.T) {
	const file = "testdata/five-year.json"
	for _, tt := range []struct {
		name   string
		change func(*Bundle)
		want   string
	}{
		{"unknown version", func(b *Bundle) { b.SchemaVersion = 3 }, "unsupported schemaVersion"},
		{"new fields in v1", func(b *Bundle) { b.SchemaVersion = 1 }, "require schemaVersion 2"},
		{"missing duration", func(b *Bundle) { b.Curricula[0].DurationYears = 0 }, "durationYears"},
		{"four-year course range", func(b *Bundle) { b.Curricula[0].DurationYears = 4 }, "invalid semester range for 4-year"},
		{"course beyond fifth year", func(b *Bundle) { b.Curricula[0].Modules[0].Courses[0].SemesterEnd = 11 }, "course \"TEST001\": invalid semester range"},
		{"practice reversed range", func(b *Bundle) { b.Curricula[0].Practice[0].SemesterEnd = 8 }, "invalid semester range"},
		{"missing course reference", func(b *Bundle) { b.Curricula[0].ElectiveGroups[0].Conditions[0].Options = []string{"missing"} }, "references missing course"},
		{"duplicate condition id", func(b *Bundle) { b.Curricula[0].ElectiveGroups[0].Conditions[0].ID = "general-elective" }, "duplicate elective group"},
		{"empty credit requirements", func(b *Bundle) { b.Curricula[0].CreditRequirements = &CreditRequirements{} }, "at least one minimum"},
		{"negative extracurricular minimum", func(b *Bundle) { *b.Curricula[0].CreditRequirements.ExtracurricularElectiveMinCredits = -1 }, "extracurricularElectiveMinCredits"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bundle, err := ReadBundle(file)
			if err != nil {
				t.Fatal(err)
			}
			tt.change(&bundle)
			if err := bundle.Validate(); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tt.want)
			}
		})
	}
}
