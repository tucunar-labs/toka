package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"toka/internal/auth"
)

const (
	defaultStatsDays = 30
	maxStatsDays     = 3650
)

type householdStats struct {
	Days          int           `json:"days"`
	Completed     int           `json:"completed"`
	Skipped       int           `json:"skipped"`
	TotalResolved int           `json:"total_resolved"`
	OnTimeCount   int           `json:"on_time_count"`
	OnTimeRate    float64       `json:"on_time_rate"`
	OverdueCount  int           `json:"overdue_count"`
	ByPerson      []personStats `json:"by_person"`
}

type personStats struct {
	PersonID      *int64  `json:"person_id"`
	Name          string  `json:"name"`
	Color         string  `json:"color"`
	AvatarEmoji   string  `json:"avatar_emoji"`
	Completed     int     `json:"completed"`
	Skipped       int     `json:"skipped"`
	OnTimeCount   int     `json:"on_time_count"`
	OnTimeRate    float64 `json:"on_time_rate"`
	CurrentStreak int     `json:"current_streak"`
	LongestStreak int     `json:"longest_streak"`
}

type personKey struct {
	id    int64
	valid bool
}

// utcDayNumber maps a timestamp to its UTC calendar day index so consecutive
// day checks are exact across month/year/leap-day boundaries and immune to DST.
func utcDayNumber(t time.Time) int64 {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400
}

// computeStreaks calculates the active streak (ending on today or yesterday)
// and the longest consecutive-day run from a member's completed day numbers.
// Duplicate entries on the same day count once; days after today are ignored
// for current_streak so clock skew cannot inflate an active streak.
func computeStreaks(days []int64, today int64) (current, longest int) {
	if len(days) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(days)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	run := 1
	longest = 1
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1]+1 {
			run++
		} else {
			run = 1
		}
		if run > longest {
			longest = run
		}
	}

	idx := len(sorted) - 1
	for idx >= 0 && sorted[idx] > today {
		idx--
	}
	if idx < 0 || sorted[idx] < today-1 {
		return 0, longest
	}

	current = 1
	for idx > 0 && sorted[idx-1] == sorted[idx]-1 {
		current++
		idx--
	}
	return current, longest
}

func parseStatsDays(raw string) int {
	if raw == "" {
		return defaultStatsDays
	}
	d, err := strconv.Atoi(raw)
	if err != nil || d <= 0 {
		return defaultStatsDays
	}
	if d > maxStatsDays {
		return maxStatsDays
	}
	return d
}

func completionRate(onTime, completed int) float64 {
	if completed == 0 {
		return 0
	}
	return float64(onTime) / float64(completed)
}

func statsHandler(database *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hid, ok := auth.RequireAuth(w, r)
		if !ok {
			return
		}

		days := parseStatsDays(r.URL.Query().Get("days"))
		now := time.Now().UTC()
		cutoff := now.AddDate(0, 0, -days)

		tx, err := database.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()

		rows, err := tx.QueryContext(r.Context(), `
			SELECT pc.id,
			       COALESCE(pc.name, 'Sin asignar') AS name,
			       COALESCE(pc.color, '') AS color,
			       COALESCE(pc.avatar_emoji, '👤') AS avatar_emoji,
			       SUM(CASE WHEN ti.status = 'done' THEN 1 ELSE 0 END) AS completed,
			       SUM(CASE WHEN ti.status = 'skipped' THEN 1 ELSE 0 END) AS skipped,
			       SUM(CASE WHEN ti.status = 'done' AND ti.completed_at <= ti.due_at THEN 1 ELSE 0 END) AS on_time_count
			FROM task_instances ti
			LEFT JOIN people pc ON pc.id = ti.completed_by_id AND pc.household_id = ti.household_id
			WHERE ti.household_id = ?
			  AND ti.status IN ('done', 'skipped')
			  AND ti.completed_at > ?
			GROUP BY pc.id
			ORDER BY completed DESC, skipped DESC, name ASC
		`, hid, cutoff)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		stats := householdStats{
			Days:     days,
			ByPerson: make([]personStats, 0),
		}

		for rows.Next() {
			var (
				personID sql.NullInt64
				p        personStats
			)
			if err := rows.Scan(
				&personID,
				&p.Name,
				&p.Color,
				&p.AvatarEmoji,
				&p.Completed,
				&p.Skipped,
				&p.OnTimeCount,
			); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			if personID.Valid {
				id := personID.Int64
				p.PersonID = &id
			}
			p.OnTimeRate = completionRate(p.OnTimeCount, p.Completed)
			stats.Completed += p.Completed
			stats.Skipped += p.Skipped
			stats.OnTimeCount += p.OnTimeCount
			stats.ByPerson = append(stats.ByPerson, p)
		}
		if rows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		stats.TotalResolved = stats.Completed + stats.Skipped
		stats.OnTimeRate = completionRate(stats.OnTimeCount, stats.Completed)

		// Compute per-member completion streaks over the same UTC window (done tasks only).
		streakRows, err := tx.QueryContext(r.Context(), `
			SELECT pc.id, ti.completed_at
			FROM task_instances ti
			LEFT JOIN people pc ON pc.id = ti.completed_by_id AND pc.household_id = ti.household_id
			WHERE ti.household_id = ?
			  AND ti.status = 'done'
			  AND ti.completed_at IS NOT NULL
			  AND ti.completed_at > ?
			ORDER BY ti.completed_at ASC
		`, hid, cutoff)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer streakRows.Close()

		daysByPerson := make(map[personKey][]int64)
		for streakRows.Next() {
			var (
				personID    sql.NullInt64
				completedAt time.Time
			)
			if err := streakRows.Scan(&personID, &completedAt); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			key := personKey{id: personID.Int64, valid: personID.Valid}
			daysByPerson[key] = append(daysByPerson[key], utcDayNumber(completedAt))
		}
		if streakRows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		today := utcDayNumber(now)
		for i := range stats.ByPerson {
			var key personKey
			if stats.ByPerson[i].PersonID != nil {
				key = personKey{id: *stats.ByPerson[i].PersonID, valid: true}
			}
			stats.ByPerson[i].CurrentStreak, stats.ByPerson[i].LongestStreak = computeStreaks(daysByPerson[key], today)
		}

		if err := tx.QueryRowContext(r.Context(), `
			SELECT COUNT(*)
			FROM task_instances ti
			JOIN task_templates tt ON tt.id = ti.template_id AND tt.household_id = ti.household_id
			WHERE ti.household_id = ?
			  AND ti.status = 'pending'
			  AND tt.is_active = true
			  AND ti.due_at < ?
		`, hid, now).Scan(&stats.OverdueCount); err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(stats)
	})
}
