package server_test

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func (e *env) stats(h house, query string) map[string]any {
	e.t.Helper()
	return e.must(200, "GET", "/stats"+query, h.token, nil)
}

func assertFloatNear(t *testing.T, label string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

func TestStatsRequiresAuth(t *testing.T) {
	e := newEnv(t)
	if got, _ := e.call("GET", "/stats", "", nil); got != 401 {
		t.Fatalf("GET /stats without token: got %d, want 401", got)
	}
	if got, _ := e.call("GET", "/stats?days=7", "invalid-token", nil); got != 401 {
		t.Fatalf("GET /stats with invalid token: got %d, want 401", got)
	}
}

func TestStatsEmptyHousehold(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Empty")

	got := e.stats(h, "")
	if int(got["days"].(float64)) != 30 {
		t.Fatalf("days: got %v, want 30", got["days"])
	}
	for _, k := range []string{"completed", "skipped", "total_resolved", "on_time_count", "overdue_count"} {
		if int(got[k].(float64)) != 0 {
			t.Errorf("%s: got %v, want 0", k, got[k])
		}
	}
	assertFloatNear(t, "on_time_rate", got["on_time_rate"].(float64), 0)

	byPerson, ok := got["by_person"].([]any)
	if !ok || len(byPerson) != 0 {
		t.Fatalf("by_person: got %#v, want empty array []", got["by_person"])
	}
}

func TestStatsCountsBreakdownOnTimeAndOverdue(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Home")
	anaID, anaToken := e.addPerson(h, "Ana")
	ana := house{token: anaToken, person: anaID, hid: h.hid}
	e.must(200, "PATCH", fmt.Sprintf("/people/%d", anaID), h.token, map[string]any{
		"color":        "#60a5fa",
		"avatar_emoji": "🐶",
	})

	now := time.Now().UTC().Truncate(time.Second)
	names := []string{
		"admin-ontime",
		"admin-late",
		"admin-skip",
		"ana-ontime",
		"ana-skip",
		"old-done-45d",
		"overdue-active",
		"upcoming-active",
		"overdue-retired",
	}
	for _, name := range names {
		e.newTemplate(h, map[string]any{"name": name})
	}
	taskByName := make(map[string]int64, len(names))
	for _, task := range e.pending(h) {
		taskByName[task["template_name"].(string)] = idOf(task)
	}

	// Set explicit due dates for predictable on-time / late / overdue checks.
	setDue := func(name string, due time.Time) {
		t.Helper()
		e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskByName[name]), h.token, map[string]any{
			"due_at": due.UTC().Format(time.RFC3339),
		})
	}
	setDue("admin-ontime", now.Add(-1*24*time.Hour))
	setDue("admin-late", now.Add(-5*24*time.Hour))
	setDue("admin-skip", now.Add(-4*24*time.Hour))
	setDue("ana-ontime", now.Add(-1*24*time.Hour))
	setDue("ana-skip", now.Add(-2*24*time.Hour))
	setDue("old-done-45d", now.Add(-44*24*time.Hour))
	setDue("overdue-active", now.Add(-2*time.Hour))
	setDue("upcoming-active", now.Add(48*time.Hour))
	setDue("overdue-retired", now.Add(-3*time.Hour))

	// Resolve tasks with explicit timestamps via sync push.
	adminRes := e.push(h,
		mutation("task.complete", map[string]any{"id": taskByName["admin-ontime"], "completed_at": now.Add(-2 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": taskByName["admin-late"], "completed_at": now.Add(-3 * 24 * time.Hour)}),
		mutation("task.skip", map[string]any{"id": taskByName["admin-skip"], "completed_at": now.Add(-3 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": taskByName["old-done-45d"], "completed_at": now.Add(-45 * 24 * time.Hour)}),
	)
	for i, r := range adminRes {
		if status(r) != 200 {
			t.Fatalf("admin mutation %d failed: %v", i, r)
		}
	}
	anaRes := e.push(ana,
		mutation("task.complete", map[string]any{"id": taskByName["ana-ontime"], "completed_at": now.Add(-1 * 24 * time.Hour)}),
		mutation("task.skip", map[string]any{"id": taskByName["ana-skip"], "completed_at": now.Add(-2 * 24 * time.Hour)}),
	)
	for i, r := range anaRes {
		if status(r) != 200 {
			t.Fatalf("ana mutation %d failed: %v", i, r)
		}
	}

	// Retire overdue-retired template so its pending instance must not count as overdue.
	for _, tpl := range e.templates(h) {
		if tpl["name"] == "overdue-retired" {
			e.must(204, "DELETE", fmt.Sprintf("/templates/%d", idOf(tpl)), h.token, nil)
		}
	}

	// Default 30-day window:
	// - admin: 2 completed (1 on-time, 1 late), 1 skipped -> rate 0.5
	// - ana:   1 completed (1 on-time), 1 skipped         -> rate 1.0
	// - total: 3 completed, 2 skipped, 5 resolved, 2 on-time -> rate 2/3
	// - overdue: 1 (overdue-active only; upcoming-active is future, overdue-retired is deleted)
	got := e.stats(h, "")
	if int(got["days"].(float64)) != 30 {
		t.Fatalf("days: got %v, want 30", got["days"])
	}
	if int(got["completed"].(float64)) != 3 {
		t.Fatalf("completed: got %v, want 3", got["completed"])
	}
	if int(got["skipped"].(float64)) != 2 {
		t.Fatalf("skipped: got %v, want 2", got["skipped"])
	}
	if int(got["total_resolved"].(float64)) != 5 {
		t.Fatalf("total_resolved: got %v, want 5", got["total_resolved"])
	}
	if int(got["on_time_count"].(float64)) != 2 {
		t.Fatalf("on_time_count: got %v, want 2", got["on_time_count"])
	}
	assertFloatNear(t, "on_time_rate", got["on_time_rate"].(float64), 2.0/3.0)
	if int(got["overdue_count"].(float64)) != 1 {
		t.Fatalf("overdue_count: got %v, want 1", got["overdue_count"])
	}

	byPerson := got["by_person"].([]any)
	if len(byPerson) != 2 {
		t.Fatalf("by_person len: got %d, want 2 (%v)", len(byPerson), byPerson)
	}

	p0 := byPerson[0].(map[string]any)
	if int64(p0["person_id"].(float64)) != h.person || p0["name"] != "Admin Home" {
		t.Fatalf("by_person[0] unexpected identity: %v", p0)
	}
	if int(p0["completed"].(float64)) != 2 || int(p0["skipped"].(float64)) != 1 || int(p0["on_time_count"].(float64)) != 1 {
		t.Fatalf("by_person[0] unexpected counts: %v", p0)
	}
	if int(p0["current_streak"].(float64)) != 0 || int(p0["longest_streak"].(float64)) != 2 {
		t.Fatalf("by_person[0] unexpected streaks: %v", p0)
	}
	assertFloatNear(t, "by_person[0].on_time_rate", p0["on_time_rate"].(float64), 0.5)

	p1 := byPerson[1].(map[string]any)
	if int64(p1["person_id"].(float64)) != anaID || p1["name"] != "Ana" || p1["color"] != "#60a5fa" || p1["avatar_emoji"] != "🐶" {
		t.Fatalf("by_person[1] unexpected identity: %v", p1)
	}
	if int(p1["completed"].(float64)) != 1 || int(p1["skipped"].(float64)) != 1 || int(p1["on_time_count"].(float64)) != 1 {
		t.Fatalf("by_person[1] unexpected counts: %v", p1)
	}
	if int(p1["current_streak"].(float64)) != 1 || int(p1["longest_streak"].(float64)) != 1 {
		t.Fatalf("by_person[1] unexpected streaks: %v", p1)
	}
	assertFloatNear(t, "by_person[1].on_time_rate", p1["on_time_rate"].(float64), 1.0)

	// 60-day window includes old-done-45d (completed on time by admin).
	got60 := e.stats(h, "?days=60")
	if int(got60["days"].(float64)) != 60 {
		t.Fatalf("days=60: got %v", got60["days"])
	}
	if int(got60["completed"].(float64)) != 4 || int(got60["on_time_count"].(float64)) != 3 || int(got60["total_resolved"].(float64)) != 6 {
		t.Fatalf("60-day stats unexpected: %v", got60)
	}
	assertFloatNear(t, "60d on_time_rate", got60["on_time_rate"].(float64), 0.75)
}

func TestStatsDaysFallbackAndCap(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Window")
	now := time.Now().UTC().Truncate(time.Second)

	e.newTemplate(h, map[string]any{"name": "within-30d"})
	e.newTemplate(h, map[string]any{"name": "outside-30d"})
	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}
	e.push(h,
		mutation("task.complete", map[string]any{"id": byName["within-30d"], "completed_at": now.Add(-10 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": byName["outside-30d"], "completed_at": now.Add(-40 * 24 * time.Hour)}),
	)

	for _, q := range []string{"?days=abc", "?days=0", "?days=-5"} {
		got := e.stats(h, q)
		if int(got["days"].(float64)) != 30 {
			t.Errorf("%s: days=%v, want 30", q, got["days"])
		}
		if int(got["completed"].(float64)) != 1 {
			t.Errorf("%s: completed=%v, want 1", q, got["completed"])
		}
	}

	capped := e.stats(h, "?days=99999")
	if int(capped["days"].(float64)) != 3650 {
		t.Fatalf("days cap: got %v, want 3650", capped["days"])
	}
	if int(capped["completed"].(float64)) != 2 {
		t.Fatalf("capped stats completed: got %v, want 2", capped["completed"])
	}
}

func TestStatsDeletedPersonAndSkippedOnlyRate(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("People")
	ghostID, ghostToken := e.addPerson(h, "Ghost")
	ghost := house{token: ghostToken, person: ghostID, hid: h.hid}

	e.newTemplate(h, map[string]any{"name": "skip-only"})
	taskID := idOf(e.pending(h)[0])
	res := e.push(ghost, mutation("task.skip", map[string]any{"id": taskID, "completed_at": time.Now().UTC().Add(-1 * time.Hour)}))
	if status(res[0]) != 200 {
		t.Fatalf("skip failed: %v", res[0])
	}

	// Deleting Ghost sets completed_by_id = NULL while preserving the history row.
	e.must(200, "DELETE", fmt.Sprintf("/people/%d", ghostID), h.token, nil)

	got := e.stats(h, "")
	if int(got["completed"].(float64)) != 0 || int(got["skipped"].(float64)) != 1 || int(got["total_resolved"].(float64)) != 1 {
		t.Fatalf("totals unexpected: %v", got)
	}
	assertFloatNear(t, "on_time_rate", got["on_time_rate"].(float64), 0)

	byPerson := got["by_person"].([]any)
	if len(byPerson) != 1 {
		t.Fatalf("by_person len: got %d, want 1", len(byPerson))
	}
	p := byPerson[0].(map[string]any)
	if p["person_id"] != nil || p["name"] != "Sin asignar" || p["avatar_emoji"] != "👤" {
		t.Fatalf("deleted person entry unexpected: %v", p)
	}
	if int(p["completed"].(float64)) != 0 || int(p["skipped"].(float64)) != 1 {
		t.Fatalf("deleted person counts unexpected: %v", p)
	}
	if int(p["current_streak"].(float64)) != 0 || int(p["longest_streak"].(float64)) != 0 {
		t.Fatalf("deleted person skipped-only streaks should be 0: %v", p)
	}
	assertFloatNear(t, "deleted person on_time_rate", p["on_time_rate"].(float64), 0)
}

func TestStatsHouseholdIsolation(t *testing.T) {
	e := newEnv(t)
	a, b := e.newHouse("A"), e.newHouse("B")

	e.newTemplate(a, map[string]any{"name": "secret-done"})
	e.newTemplate(a, map[string]any{"name": "secret-overdue"})
	byName := make(map[string]int64)
	for _, task := range e.pending(a) {
		byName[task["template_name"].(string)] = idOf(task)
	}
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", byName["secret-done"]), a.token, nil)
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", byName["secret-overdue"]), a.token, map[string]any{
		"due_at": time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339),
	})

	statsA := e.stats(a, "")
	if int(statsA["completed"].(float64)) != 1 || int(statsA["overdue_count"].(float64)) != 1 {
		t.Fatalf("stats A unexpected: %v", statsA)
	}

	statsB := e.stats(b, "")
	if int(statsB["completed"].(float64)) != 0 || int(statsB["skipped"].(float64)) != 0 || int(statsB["overdue_count"].(float64)) != 0 {
		t.Fatalf("stats B leaked A data: %v", statsB)
	}
	if len(statsB["by_person"].([]any)) != 0 {
		t.Fatalf("stats B leaked A people: %v", statsB["by_person"])
	}
}

func TestStatsIncludesHistoryFromDeletedTemplate(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("History")
	tplID := e.newTemplate(h, map[string]any{"name": "temporary"})
	taskID := idOf(e.pending(h)[0])

	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", taskID), h.token, nil)
	e.must(204, "DELETE", fmt.Sprintf("/templates/%d", tplID), h.token, nil)

	got := e.stats(h, "")
	if int(got["completed"].(float64)) != 1 || int(got["overdue_count"].(float64)) != 0 {
		t.Fatalf("deleted template completed task should stay in stats: %v", got)
	}
}

func TestStatsPerMemberStreaksAndWindow(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Streaks")
	anaID, anaToken := e.addPerson(h, "Ana")
	ana := house{token: anaToken, person: anaID, hid: h.hid}

	// Anchor timestamps around UTC day boundaries (using a slightly past moment for "today").
	now := time.Now().UTC().Truncate(time.Second)
	todayBase := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	dayAt := func(offsetDays, hour int) time.Time {
		t := todayBase.AddDate(0, 0, offsetDays).Add(time.Duration(hour) * time.Hour)
		if t.After(now) {
			return todayBase
		}
		return t
	}

	// Admin: 4-day streak ending 3 days ago (-6,-5,-4,-3), gap at -2, then 2-day streak ending today (-1,0)
	// plus duplicate completion today and a skipped task on -2 (which must NOT bridge the gap).
	// Expected in 30d: current=2, longest=4.
	// Expected in 5d window: depends on exact hour, so we also add an older 5-day streak at -45..-41.
	adminDoneOffsets := []struct {
		name   string
		offset int
		hour   int
	}{
		{"a-old-1", -45, 12},
		{"a-old-2", -44, 12},
		{"a-old-3", -43, 12},
		{"a-old-4", -42, 12},
		{"a-old-5", -41, 12},
		{"a-1", -6, 12},
		{"a-2", -5, 12},
		{"a-3", -4, 12},
		{"a-4", -3, 12},
		{"a-5", -1, 12},
		{"a-6", 0, 0},
		{"a-7", 0, 1}, // duplicate day
	}
	for _, item := range adminDoneOffsets {
		e.newTemplate(h, map[string]any{"name": item.name})
	}
	e.newTemplate(h, map[string]any{"name": "a-skip-gap"})

	// Ana: 2-day streak ending yesterday (-2, -1) -> current=2 (still alive), longest=2.
	for _, name := range []string{"ana-1", "ana-2"} {
		e.newTemplate(h, map[string]any{"name": name})
	}

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	adminMuts := make([]map[string]any, 0, len(adminDoneOffsets)+1)
	for _, item := range adminDoneOffsets {
		adminMuts = append(adminMuts, mutation("task.complete", map[string]any{
			"id":           byName[item.name],
			"completed_at": dayAt(item.offset, item.hour),
		}))
	}
	adminMuts = append(adminMuts, mutation("task.skip", map[string]any{
		"id":           byName["a-skip-gap"],
		"completed_at": dayAt(-2, 12),
	}))
	for i, r := range e.push(h, adminMuts...) {
		if status(r) != 200 {
			t.Fatalf("admin mutation %d failed: %v", i, r)
		}
	}

	for i, r := range e.push(ana,
		mutation("task.complete", map[string]any{"id": byName["ana-1"], "completed_at": dayAt(-2, 12)}),
		mutation("task.complete", map[string]any{"id": byName["ana-2"], "completed_at": dayAt(-1, 12)}),
	) {
		if status(r) != 200 {
			t.Fatalf("ana mutation %d failed: %v", i, r)
		}
	}

	got30 := e.stats(h, "?days=30")
	byPerson := got30["by_person"].([]any)
	if len(byPerson) != 2 {
		t.Fatalf("by_person len: got %d, want 2", len(byPerson))
	}
	adminStats := byPerson[0].(map[string]any)
	if int64(adminStats["person_id"].(float64)) != h.person {
		t.Fatalf("expected admin first, got %v", adminStats)
	}
	if int(adminStats["current_streak"].(float64)) != 2 || int(adminStats["longest_streak"].(float64)) != 4 {
		t.Fatalf("admin 30d streaks: got current=%v longest=%v, want 2 and 4",
			adminStats["current_streak"], adminStats["longest_streak"])
	}

	anaStats := byPerson[1].(map[string]any)
	if int64(anaStats["person_id"].(float64)) != anaID {
		t.Fatalf("expected ana second, got %v", anaStats)
	}
	if int(anaStats["current_streak"].(float64)) != 2 || int(anaStats["longest_streak"].(float64)) != 2 {
		t.Fatalf("ana 30d streaks: got current=%v longest=%v, want 2 and 2",
			anaStats["current_streak"], anaStats["longest_streak"])
	}

	// Expanding to 60 days includes admin's older 5-day streak (-45..-41).
	got60 := e.stats(h, "?days=60")
	admin60 := got60["by_person"].([]any)[0].(map[string]any)
	if int(admin60["current_streak"].(float64)) != 2 || int(admin60["longest_streak"].(float64)) != 5 {
		t.Fatalf("admin 60d streaks: got current=%v longest=%v, want 2 and 5",
			admin60["current_streak"], admin60["longest_streak"])
	}
}
