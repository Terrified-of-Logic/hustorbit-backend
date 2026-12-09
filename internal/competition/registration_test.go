package competition

import (
	"testing"
	"time"
)

func TestRegistrationCutoffsAndEntryWindow(t *testing.T) {
	dateOnly := Window{Entry: true, Verification: "verified", OpensAt: "2026-12-01", ClosesAt: "2026-12-08"}
	atEndOfDay := time.Date(2026, 12, 8, 23, 59, 59, 0, beijing)
	if got := dateOnly.Status(atEndOfDay.UTC()); got != Open {
		t.Fatalf("date-only window status = %s, want open", got)
	}
	if got := dateOnly.Status(atEndOfDay.Add(time.Second)); got != Closed {
		t.Fatalf("status at Beijing midnight = %s, want closed", got)
	}
	exact := Window{Entry: true, Verification: "verified", OpensAt: "2026-12-01", ClosesAt: "2026-12-08T20:00:00+08:00"}
	advancement := Window{Verification: "verified", OpensAt: "2026-12-08", ClosesAt: "2026-12-12"}
	edition := Edition{Windows: []Window{exact, advancement}}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if got, _ := edition.Registration(now); got != Closed || advancement.Status(now) != Open {
		t.Fatalf("edition status = %s, want closed even with an open advancement window", got)
	}
	edition.Windows[0].Verification = "conflict"
	if got, _ := edition.Registration(now); got != Conflict {
		t.Fatalf("conflicting entry status = %s, want conflict", got)
	}
}
