package server

import (
	"testing"
	"time"
)

func TestGradeAtAcademicYearBoundary(t *testing.T) {
	start := time.Date(2026, 8, 31, 16, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		entry int
		at    time.Time
		want  string
	}{
		{2025, start.Add(-time.Second), "大一"},
		{2025, start, "大二"},
		{2024, start, "大三"},
		{2020, start, "大四"},
		{2027, start, "大一"},
	} {
		if got := gradeAt(tc.entry, tc.at); got != tc.want {
			t.Errorf("entry %d at %v: got %s, want %s", tc.entry, tc.at, got, tc.want)
		}
	}
}
