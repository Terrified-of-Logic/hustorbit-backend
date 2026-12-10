package competition

import "time"

type RegistrationStatus string

const (
	Open        RegistrationStatus = "open"
	Upcoming    RegistrationStatus = "upcoming"
	Conflict    RegistrationStatus = "conflict"
	Unannounced RegistrationStatus = "unannounced"
	Closed      RegistrationStatus = "closed"
	Cancelled   RegistrationStatus = "cancelled"
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

func (status RegistrationStatus) Rank() int {
	switch status {
	case Open:
		return 0
	case Upcoming:
		return 1
	case Conflict:
		return 2
	case Unannounced:
		return 3
	case Closed:
		return 4
	case Cancelled:
		return 5
	default:
		return -1
	}
}

func (e Edition) Registration(now time.Time) (RegistrationStatus, time.Time) {
	if e.PublicationStatus == "cancelled" {
		return Cancelled, time.Time{}
	}
	window, ok := e.EntryWindow(now, "")
	if ok {
		status, deadline := window.registration(now)
		if status != Unannounced {
			return status, deadline
		}
	}
	if end, _ := boundary(e.EventEnd, true); !end.IsZero() && !now.Before(end) {
		return Closed, time.Time{}
	}
	return Unannounced, time.Time{}
}

// EntryWindow returns the best entry path for a visitor. Advancement windows
// are detail-only. An empty scope considers entry windows at every level.
func (e Edition) EntryWindow(now time.Time, scope string) (Window, bool) {
	var selected Window
	var best RegistrationStatus
	var date time.Time
	for _, window := range e.Windows {
		if !window.Entry || (scope != "" && window.Scope != scope) {
			continue
		}
		status, candidate := window.registration(now)
		if best == "" || status.Rank() < best.Rank() ||
			(status == best && !candidate.IsZero() && (date.IsZero() ||
				(status == Closed && candidate.After(date)) ||
				(status != Closed && candidate.Before(date)))) {
			selected, best, date = window, status, candidate
		}
	}
	return selected, best != ""
}

func (w Window) Status(now time.Time) RegistrationStatus {
	status, _ := w.registration(now)
	return status
}

func (w Window) registration(now time.Time) (RegistrationStatus, time.Time) {
	if w.Verification == "conflict" {
		return Conflict, time.Time{}
	}
	if w.Verification != "verified" {
		return Unannounced, time.Time{}
	}
	start, _ := boundary(w.OpensAt, false)
	end, _ := boundary(w.ClosesAt, true)
	switch {
	case !end.IsZero() && !now.Before(end):
		return Closed, end
	case !start.IsZero() && now.Before(start):
		return Upcoming, start
	case !start.IsZero() && !end.IsZero():
		return Open, end
	default:
		return Unannounced, time.Time{}
	}
}

// A date-only deadline is inclusive of that Beijing calendar day; precise
// timestamps are exclusive cutoffs.
func boundary(value string, deadline bool) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if len(value) != len(time.DateOnly) {
		return time.Parse(time.RFC3339, value)
	}
	date, err := time.ParseInLocation(time.DateOnly, value, beijing)
	if err == nil && deadline {
		date = date.AddDate(0, 0, 1)
	}
	return date, err
}
