package store

import (
	"context"
	"time"
)

var adminLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type AdminOverview struct {
	AsOf         time.Time `json:"asOf"`
	Users        int       `json:"users"`
	Disabled     int       `json:"disabled"`
	Profiles     int       `json:"profiles"`
	Connected    int       `json:"connected"`
	Competitions int       `json:"competitions"`
	Favorites    int       `json:"favorites"`
	Plans        int       `json:"plans"`
	Teams        int       `json:"teams"`
	Curricula    int       `json:"curricula"`
	Policies     int       `json:"policies"`
	Courses      int       `json:"courses"`
	Turns        int       `json:"turns"`
	Pending      struct {
		Leads        int `json:"leads"`
		Competitions int `json:"competitions"`
		Curricula    int `json:"curricula"`
		Policies     int `json:"policies"`
	} `json:"pending"`
	Trend   []AdminDay           `json:"trend"`
	Popular []PopularCompetition `json:"popular"`
}

type AdminDay struct {
	Date      string `json:"date"`
	Users     int    `json:"users"`
	Favorites int    `json:"favorites"`
	Turns     int    `json:"turns"`
}

type PopularCompetition struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Favorites int    `json:"favorites"`
}

// AdminOverview counts existing records rather than inferred visits or signups at organizers' sites.
func (s *Store) AdminOverview(ctx context.Context, now time.Time) (AdminOverview, error) {
	now = now.In(adminLocation)
	out := AdminOverview{AsOf: now, Trend: make([]AdminDay, 30), Popular: []PopularCompetition{}}
	err := s.db.QueryRowContext(ctx, `SELECT
        (SELECT count(*) FROM users), (SELECT count(*) FROM users WHERE disabled=1),
        (SELECT count(*) FROM student_profiles), (SELECT count(*) FROM bingyan_bindings WHERE status='connected'),
        (SELECT count(*) FROM current_competition_editions WHERE publication_status='published'),
        (SELECT count(*) FROM competition_favorites), (SELECT count(*) FROM competition_plans),
        (SELECT count(*) FROM teams), (SELECT count(*) FROM academic_curricula WHERE status='published'),
        (SELECT count(*) FROM academic_policies WHERE status='published' AND id!='general'),
        (SELECT count(*) FROM manual_courses), (SELECT count(*) FROM ai_chat_turns),
        (SELECT count(*) FROM competition_leads WHERE status='pending'),
        (SELECT count(*) FROM catalog_reviews WHERE status='pending_review' AND kind='competitions'),
        (SELECT count(*) FROM catalog_reviews WHERE status='pending_review' AND kind='curricula'),
        (SELECT count(*) FROM catalog_reviews WHERE status='pending_review' AND kind='policies')`).Scan(
		&out.Users, &out.Disabled, &out.Profiles, &out.Connected, &out.Competitions, &out.Favorites, &out.Plans,
		&out.Teams, &out.Curricula, &out.Policies, &out.Courses, &out.Turns, &out.Pending.Leads,
		&out.Pending.Competitions, &out.Pending.Curricula, &out.Pending.Policies)
	if err != nil {
		return out, err
	}
	// Fixed UTC+8 day boundaries. Account dates are seconds, favorite and AI dates are milliseconds.
	start := time.Date(now.Year(), now.Month(), now.Day()-len(out.Trend)+1, 0, 0, 0, 0, now.Location())
	for i := range out.Trend {
		out.Trend[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT (created_at-?)/86400, count(*), 0, 0 FROM users WHERE created_at BETWEEN ? AND ? GROUP BY 1
        UNION ALL SELECT (created_at-?)/86400000, 0, count(*), 0 FROM competition_favorites WHERE created_at BETWEEN ? AND ? GROUP BY 1
        UNION ALL SELECT (created_at-?)/86400000, 0, 0, count(*) FROM ai_chat_turns WHERE created_at BETWEEN ? AND ? GROUP BY 1`,
		start.Unix(), start.Unix(), now.Unix(), start.UnixMilli(), start.UnixMilli(), now.UnixMilli(), start.UnixMilli(), start.UnixMilli(), now.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var day, users, favorites, turns int
		if err := rows.Scan(&day, &users, &favorites, &turns); err != nil {
			return out, err
		}
		out.Trend[day].Users += users
		out.Trend[day].Favorites += favorites
		out.Trend[day].Turns += turns
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	popular, err := s.db.QueryContext(ctx, `SELECT e.edition_id,json_extract(e.payload,'$.name'),count(*)
        FROM competition_favorites f JOIN current_competition_editions e ON f.edition_id=e.edition_id
        WHERE e.publication_status='published' GROUP BY e.edition_id ORDER BY count(*) DESC,e.edition_id LIMIT 5`)
	if err != nil {
		return out, err
	}
	defer popular.Close()
	for popular.Next() {
		var row PopularCompetition
		if err := popular.Scan(&row.ID, &row.Name, &row.Favorites); err != nil {
			return out, err
		}
		out.Popular = append(out.Popular, row)
	}
	return out, popular.Err()
}
