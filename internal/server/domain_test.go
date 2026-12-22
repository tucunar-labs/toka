package server_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func (e *env) history(h house, query string) []map[string]any {
	e.t.Helper()
	code, out := e.call("GET", "/tasks/history"+query, h.token, nil)
	if code != 200 {
		e.t.Fatalf("GET /tasks/history%s: status %d, body %v", query, code, out)
	}
	arr, _ := out.([]any)
	res := make([]map[string]any, 0, len(arr))
	for _, v := range arr {
		res = append(res, v.(map[string]any))
	}
	return res
}

func (e *env) templates(h house) []map[string]any {
	e.t.Helper()
	code, out := e.call("GET", "/templates", h.token, nil)
	if code != 200 {
		e.t.Fatalf("GET /templates: status %d, body %v", code, out)
	}
	arr, _ := out.([]any)
	res := make([]map[string]any, 0, len(arr))
	for _, v := range arr {
		res = append(res, v.(map[string]any))
	}
	return res
}

func (e *env) addPerson(h house, name string) (int64, string) {
	e.t.Helper()
	r := e.must(201, "POST", fmt.Sprintf("/households/%d/people", h.hid), h.token, map[string]any{"name": name})
	return int64(r["id"].(float64)), r["token"].(string)
}

func hasTombstone(pull map[string]any, entity string, id int64) bool {
	deleted, _ := pull["deleted"].([]any)
	for _, d := range deleted {
		m := d.(map[string]any)
		if m["entity"] == entity && idOf(m) == id {
			return true
		}
	}
	return false
}

// ── Scheduling & initial due dates ───────────────────────────────────────────

func TestCreateTemplateInitialDueDateAndDefaults(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	anaID, _ := e.addPerson(h, "Ana")

	before := time.Now().UTC()
	e.must(201, "POST", "/templates", h.token, map[string]any{
		"name":                  "Recurrente 3d",
		"description":           "",
		"recurrence_days":       3,
		"preferred_assignee_id": anaID,
		"reminder_times":        "",
	})
	e.must(201, "POST", "/templates", h.token, map[string]any{
		"name": "Una vez",
	})

	tpls := e.templates(h)
	if len(tpls) != 2 {
		t.Fatalf("expected 2 templates, got %d", len(tpls))
	}
	// Empty strings should be normalized to null.
	if tpls[0]["description"] != nil || tpls[0]["reminder_times"] != nil {
		t.Fatalf("expected empty description/reminder_times to be nil: %v", tpls[0])
	}

	tasks := e.pending(h)
	if len(tasks) != 2 {
		t.Fatalf("expected 2 pending tasks, got %d", len(tasks))
	}

	byName := make(map[string]map[string]any, len(tasks))
	for _, task := range tasks {
		byName[task["template_name"].(string)] = task
	}

	recDue := parseTime(t, byName["Recurrente 3d"]["due_at"])
	if d := recDue.Sub(before.Add(3 * 24 * time.Hour)); d < -time.Second || d > 5*time.Second {
		t.Fatalf("recurring initial due_at %v, want ≈ %v", recDue, before.Add(3*24*time.Hour))
	}
	if got := byName["Recurrente 3d"]["assigned_to_id"]; got == nil || int64(got.(float64)) != anaID {
		t.Fatalf("expected preferred assignee %d on first instance, got %v", anaID, got)
	}

	onceDue := parseTime(t, byName["Una vez"]["due_at"])
	if d := onceDue.Sub(before.Add(7 * 24 * time.Hour)); d < -time.Second || d > 5*time.Second {
		t.Fatalf("one-shot initial due_at %v, want ≈ %v", onceDue, before.Add(7*24*time.Hour))
	}
	if byName["Una vez"]["assigned_to_id"] != nil {
		t.Fatalf("expected nil assignee on unassigned one-shot, got %v", byName["Una vez"]["assigned_to_id"])
	}
}

func TestRecurrenceChainedCompletionsAndPreferredAssignee(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	anaID, _ := e.addPerson(h, "Ana")
	bobID, _ := e.addPerson(h, "Bob")

	tpl := e.newTemplate(h, map[string]any{
		"name":                  "Regar plantas",
		"recurrence_days":       4,
		"preferred_assignee_id": anaID,
	})

	// Complete instance 1 -> instance 2 assigned to Ana, due ~now + 4d.
	first := e.pending(h)[0]
	before1 := time.Now().UTC()
	r1 := e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", idOf(first)), h.token, nil)
	due2 := parseTime(t, r1["next_due_at"])
	if d := due2.Sub(before1.Add(4 * 24 * time.Hour)); d < -time.Second || d > 5*time.Second {
		t.Fatalf("instance 2 due_at %v, want ≈ +4d", due2)
	}

	second := e.pending(h)[0]
	if idOf(second) == idOf(first) {
		t.Fatal("instance 2 should have a new id")
	}
	if int64(second["assigned_to_id"].(float64)) != anaID {
		t.Fatalf("instance 2 assignee %v, want %d", second["assigned_to_id"], anaID)
	}

	// Changing preferred assignee does not retroactively alter the pending instance,
	// but propagates to instance 3 when instance 2 is skipped.
	e.must(200, "PATCH", fmt.Sprintf("/templates/%d", tpl), h.token, map[string]any{
		"preferred_assignee_id": bobID,
	})
	if int64(e.pending(h)[0]["assigned_to_id"].(float64)) != anaID {
		t.Fatal("existing pending instance assignee should remain unchanged")
	}

	before2 := time.Now().UTC()
	r2 := e.must(200, "POST", fmt.Sprintf("/tasks/%d/skip", idOf(second)), h.token, nil)
	due3 := parseTime(t, r2["next_due_at"])
	if d := due3.Sub(before2.Add(4 * 24 * time.Hour)); d < -time.Second || d > 5*time.Second {
		t.Fatalf("instance 3 due_at %v, want ≈ +4d", due3)
	}

	third := e.pending(h)[0]
	if idOf(third) == idOf(second) {
		t.Fatal("instance 3 should have a new id")
	}
	if int64(third["assigned_to_id"].(float64)) != bobID {
		t.Fatalf("instance 3 assignee %v, want %d", third["assigned_to_id"], bobID)
	}
}

func TestRecurrenceChangeAppliesOnlyToNextInstance(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	tpl := e.newTemplate(h, map[string]any{"name": "Lavar", "recurrence_days": 7})

	first := e.pending(h)[0]
	originalDue := parseTime(t, first["due_at"])

	// Update recurrence from 7 to 2 days: existing pending due_at stays put.
	r := e.must(200, "POST", fmt.Sprintf("/templates/%d/recurrence", tpl), h.token, map[string]any{"recurrence_days": 2})
	if int(r["recurrence_days"].(float64)) != 2 {
		t.Fatalf("expected recurrence_days=2, got %v", r)
	}
	if got := parseTime(t, e.pending(h)[0]["due_at"]); !got.Equal(originalDue) {
		t.Fatalf("existing pending due_at changed from %v to %v", originalDue, got)
	}

	// Next generated instance uses 2 days.
	before := time.Now().UTC()
	comp := e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", idOf(first)), h.token, nil)
	nextDue := parseTime(t, comp["next_due_at"])
	if d := nextDue.Sub(before.Add(2 * 24 * time.Hour)); d < -time.Second || d > 5*time.Second {
		t.Fatalf("next_due_at %v, want ≈ +2d", nextDue)
	}

	// Negative / 0 / null all clear recurrence to one-shot.
	for _, val := range []any{-5, 0, nil} {
		resp := e.must(200, "POST", fmt.Sprintf("/templates/%d/recurrence", tpl), h.token, map[string]any{"recurrence_days": val})
		if resp["recurrence_days"] != nil {
			t.Fatalf("recurrence_days=%v should clear to nil, got %v", val, resp["recurrence_days"])
		}
	}

	second := e.pending(h)[0]
	comp2 := e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", idOf(second)), h.token, nil)
	if _, hasNext := comp2["next_due_at"]; hasNext {
		t.Fatalf("one-shot should not generate next instance: %v", comp2)
	}
	if p := e.pending(h); len(p) != 0 {
		t.Fatalf("expected 0 pending after completing one-shot, got %v", p)
	}
}

func TestUpdateTemplateCoalesceAndDeactivate(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	tpl := e.newTemplate(h, map[string]any{
		"name":            "Original",
		"description":     "Desc",
		"recurrence_days": 5,
		"reminder_times":  "09:00,20:00",
	})
	first := idOf(e.pending(h)[0])
	// Complete one instance so we can verify history is preserved when deactivated.
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", first), h.token, nil)
	pendingID := idOf(e.pending(h)[0])

	// Partial update leaves untouched fields intact.
	updated := e.must(200, "PATCH", fmt.Sprintf("/templates/%d", tpl), h.token, map[string]any{
		"name": "Renombrada",
	})
	if updated["name"] != "Renombrada" ||
		updated["description"] != "Desc" ||
		int(updated["recurrence_days"].(float64)) != 5 ||
		updated["reminder_times"] != "09:00,20:00" ||
		updated["is_active"] != true {
		t.Fatalf("COALESCE failed on partial update: %v", updated)
	}

	// Deactivating via PATCH retires pending instances and emits tombstones,
	// while keeping resolved history intact.
	cursor := int64(e.pull(h, 0)["cursor"].(float64))
	deact := e.must(200, "PATCH", fmt.Sprintf("/templates/%d", tpl), h.token, map[string]any{
		"is_active": false,
	})
	if deact["is_active"] != false {
		t.Fatalf("expected is_active=false, got %v", deact)
	}
	if p := e.pending(h); len(p) != 0 {
		t.Fatalf("expected 0 pending after deactivate, got %v", p)
	}
	if hist := e.history(h, ""); len(hist) != 1 || idOf(hist[0]) != first {
		t.Fatalf("expected completed task %d preserved in history, got %v", first, hist)
	}

	p := e.pull(h, cursor)
	if !hasTombstone(p, "task", pendingID) {
		t.Fatalf("expected tombstone for retired task %d in %v", pendingID, p["deleted"])
	}
	foundInactive := false
	for _, raw := range p["templates"].([]any) {
		m := raw.(map[string]any)
		if idOf(m) == tpl && m["is_active"] == false {
			foundInactive = true
		}
	}
	if !foundInactive {
		t.Fatalf("expected inactive template %d in sync pull: %v", tpl, p["templates"])
	}
}

// ── Ordering, history, and updates ───────────────────────────────────────────

func TestPendingTasksOrdering(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	now := time.Now().UTC()

	e.newTemplate(h, map[string]any{"name": "later"})
	e.newTemplate(h, map[string]any{"name": "overdue-old"})
	e.newTemplate(h, map[string]any{"name": "overdue-recent"})
	e.newTemplate(h, map[string]any{"name": "soon"})

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	dueTimes := map[string]time.Time{
		"later":          now.Add(72 * time.Hour),
		"overdue-old":    now.Add(-48 * time.Hour),
		"overdue-recent": now.Add(-2 * time.Hour),
		"soon":           now.Add(4 * time.Hour),
	}
	for name, due := range dueTimes {
		e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", byName[name]), h.token, map[string]any{
			"due_at": due.Format(time.RFC3339Nano),
		})
	}

	got := e.pending(h)
	wantOrder := []string{"overdue-old", "overdue-recent", "soon", "later"}
	if len(got) != len(wantOrder) {
		t.Fatalf("expected %d tasks, got %d", len(wantOrder), len(got))
	}
	for i, want := range wantOrder {
		if got[i]["template_name"] != want {
			t.Errorf("position %d: got %v, want %s", i, got[i]["template_name"], want)
		}
	}
}

func TestTaskHistoryWindowAndOrdering(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	now := time.Now().UTC()

	for _, name := range []string{"old-40d", "recent-2d", "recent-10d-skip", "still-pending"} {
		e.newTemplate(h, map[string]any{"name": name})
	}
	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	// Use sync mutations so we can set exact past completed_at timestamps.
	res := e.push(h,
		mutation("task.complete", map[string]any{"id": byName["old-40d"], "completed_at": now.Add(-40 * 24 * time.Hour)}),
		mutation("task.skip", map[string]any{"id": byName["recent-10d-skip"], "completed_at": now.Add(-10 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": byName["recent-2d"], "completed_at": now.Add(-2 * 24 * time.Hour)}),
	)
	for i, r := range res {
		if status(r) != 200 {
			t.Fatalf("mutation %d failed: %v", i, r)
		}
	}

	// Default window (30 days): excludes old-40d and still-pending, ordered newest first.
	h30 := e.history(h, "")
	if len(h30) != 2 || h30[0]["template_name"] != "recent-2d" || h30[1]["template_name"] != "recent-10d-skip" {
		t.Fatalf("default history unexpected: %v", h30)
	}
	if h30[1]["status"] != "skipped" {
		t.Fatalf("expected skipped status in history, got %v", h30[1]["status"])
	}

	// Narrow window (5 days): only recent-2d.
	h5 := e.history(h, "?days=5")
	if len(h5) != 1 || h5[0]["template_name"] != "recent-2d" {
		t.Fatalf("5-day history unexpected: %v", h5)
	}

	// Wide window (60 days): includes all 3 resolved tasks.
	h60 := e.history(h, "?days=60")
	if len(h60) != 3 || h60[2]["template_name"] != "old-40d" {
		t.Fatalf("60-day history unexpected: %v", h60)
	}

	// Invalid / non-positive days falls back to default 30.
	for _, q := range []string{"?days=abc", "?days=0", "?days=-7"} {
		if got := e.history(h, q); len(got) != 2 {
			t.Errorf("history%s: got %d items, want fallback to 30d (2 items)", q, len(got))
		}
	}
}

func TestUpdateTaskDueAtNotesAndCoalesce(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.newTemplate(h, map[string]any{"name": "t"})
	taskID := idOf(e.pending(h)[0])

	// Accepts RFC3339 with non-UTC offset and stores UTC.
	target := "2030-05-10T22:00:00-04:00"
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{
		"due_at": target,
		"notes":  "nota inicial",
	})
	wantUTC, _ := time.Parse(time.RFC3339, target)
	got := e.pending(h)[0]
	if !parseTime(t, got["due_at"]).Equal(wantUTC.UTC()) {
		t.Fatalf("due_at %v, want %v", got["due_at"], wantUTC.UTC())
	}
	if got["notes"] != "nota inicial" {
		t.Fatalf("notes %v, want nota inicial", got["notes"])
	}

	// Accepts RFC3339Nano and omits notes -> preserves existing notes via COALESCE.
	targetNano := "2030-05-11T12:34:56.789123Z"
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{
		"due_at": targetNano,
	})
	wantNano, _ := time.Parse(time.RFC3339Nano, targetNano)
	got = e.pending(h)[0]
	if !parseTime(t, got["due_at"]).Equal(wantNano) {
		t.Fatalf("due_at nano %v, want %v", got["due_at"], wantNano)
	}
	if got["notes"] != "nota inicial" {
		t.Fatalf("COALESCE should keep existing notes, got %v", got["notes"])
	}

	// Rejects malformed due_at and oversized notes (> 2000 runes).
	e.must(400, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{"due_at": "not-a-date"})
	e.must(400, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{"notes": strings.Repeat("n", 2001)})

	// 2000 multi-byte runes (emojis) is accepted because validation counts runes, not bytes.
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{"notes": strings.Repeat("🔥", 2000)})

	// Completing without notes preserves existing notes.
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", taskID), h.token, map[string]any{})
	hist := e.history(h, "")
	if len(hist) != 1 || hist[0]["notes"] != strings.Repeat("🔥", 2000) {
		t.Fatalf("complete with nil notes should preserve notes")
	}
}

func TestCompleteTaskNotesTooLongRejected(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.newTemplate(h, map[string]any{"name": "t"})
	taskID := idOf(e.pending(h)[0])

	e.must(400, "POST", fmt.Sprintf("/tasks/%d/complete", taskID), h.token, map[string]any{
		"notes": strings.Repeat("a", 2001),
	})
	if len(e.pending(h)) != 1 {
		t.Fatal("task should remain pending after rejected completion")
	}
}

// ── Offline sync edge cases ──────────────────────────────────────────────────

func TestUncompleteSkippedAndResolvedChildPreserved(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.newTemplate(h, map[string]any{"name": "skip-me", "recurrence_days": 3})
	e.newTemplate(h, map[string]any{"name": "chain", "recurrence_days": 3})

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	// Case 1: uncompleting a skipped task restores it to pending and removes pending child.
	skipID := byName["skip-me"]
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/skip", skipID), h.token, nil)
	if r := e.push(h, mutation("task.uncomplete", map[string]any{"id": skipID}))[0]; status(r) != 200 {
		t.Fatalf("uncomplete skipped: %v", r)
	}
	foundSkip := false
	for _, task := range e.pending(h) {
		if task["template_name"] == "skip-me" {
			if idOf(task) != skipID {
				t.Fatalf("expected original task %d restored, got %d", skipID, idOf(task))
			}
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatal("skipped task was not restored to pending")
	}

	// Case 2: parent completed -> child completed -> uncomplete parent leaves resolved child intact.
	chain1 := byName["chain"]
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", chain1), h.token, nil)
	var chain2 int64
	for _, task := range e.pending(h) {
		if task["template_name"] == "chain" {
			chain2 = idOf(task)
		}
	}
	if chain2 == 0 || chain2 == chain1 {
		t.Fatalf("expected generated child for chain1=%d, got %d", chain1, chain2)
	}
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", chain2), h.token, nil)
	if r := e.push(h, mutation("task.uncomplete", map[string]any{"id": chain1}))[0]; status(r) != 200 {
		t.Fatalf("uncomplete chain1: %v", r)
	}
	// chain2 stays done in history, while chain1 is back in pending (plus chain3 generated from chain2).
	histIDs := make(map[int64]bool)
	for _, item := range e.history(h, "") {
		histIDs[idOf(item)] = true
	}
	if !histIDs[chain2] {
		t.Fatalf("already-resolved child %d should remain in history", chain2)
	}
}

func TestOfflineSkipUsesClientTimeAndClampsFuture(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.newTemplate(h, map[string]any{"name": "past", "recurrence_days": 5})
	e.newTemplate(h, map[string]any{"name": "future", "recurrence_days": 5})

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	twoDaysAgo := time.Now().UTC().Add(-48 * time.Hour)
	inTenDays := time.Now().UTC().Add(10 * 24 * time.Hour)
	res := e.push(h,
		mutation("task.skip", map[string]any{"id": byName["past"], "completed_at": twoDaysAgo}),
		mutation("task.skip", map[string]any{"id": byName["future"], "completed_at": inTenDays}),
		mutation("task.complete", map[string]any{"id": byName["past"], "notes": strings.Repeat("x", 2001)}),
	)

	body := func(r map[string]any) map[string]any { return r["body"].(map[string]any) }
	if status(res[0]) != 200 || status(res[1]) != 200 || status(res[2]) != 400 {
		t.Fatalf("unexpected statuses: %v", res)
	}
	if body(res[0])["status"] != "skipped" {
		t.Fatalf("expected skipped status: %v", body(res[0]))
	}
	if got, want := parseTime(t, body(res[0])["next_due_at"]), twoDaysAgo.Add(5*24*time.Hour); got.Sub(want).Abs() > time.Second {
		t.Errorf("past skip next_due_at %v, want ≈ %v", got, want)
	}
	if got, max := parseTime(t, body(res[1])["next_due_at"]), time.Now().UTC().Add(5*24*time.Hour+5*time.Second); got.After(max) {
		t.Errorf("future skip completed_at not clamped: %v > %v", got, max)
	}
}

func TestTemplateSetRecurrenceViaSync(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	tpl := e.newTemplate(h, map[string]any{"name": "sync-rec", "recurrence_days": 3})

	res := e.push(h,
		mutation("template.set_recurrence", map[string]any{"id": tpl, "recurrence_days": 14}),
		mutation("template.set_recurrence", map[string]any{"id": tpl, "recurrence_days": nil}),
		mutation("template.set_recurrence", map[string]any{"id": tpl, "recurrence_days": 3651}),
		mutation("template.set_recurrence", map[string]any{"id": 99999, "recurrence_days": 5}),
	)
	want := []int{200, 200, 400, 404}
	for i, r := range res {
		if status(r) != want[i] {
			t.Errorf("mutation %d: status %d, want %d (%v)", i, status(r), want[i], r)
		}
	}
	if b := res[0]["body"].(map[string]any); int(b["recurrence_days"].(float64)) != 14 {
		t.Fatalf("expected recurrence_days=14, got %v", b)
	}
	if b := res[1]["body"].(map[string]any); b["recurrence_days"] != nil {
		t.Fatalf("expected recurrence_days=nil, got %v", b)
	}
	if e.templates(h)[0]["recurrence_days"] != nil {
		t.Fatalf("expected cleared recurrence_days in GET /templates: %v", e.templates(h)[0])
	}
}

func TestTemplateCreateClientIDDoesNotRecreateInstanceAfterCompletion(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")

	m1 := mutation("template.create", map[string]any{"client_id": "cid-once", "name": "Una vez"})
	if r := e.push(h, m1)[0]; status(r) != 201 {
		t.Fatalf("create failed: %v", r)
	}
	taskID := idOf(e.pending(h)[0])
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", taskID), h.token, nil)
	if len(e.pending(h)) != 0 {
		t.Fatal("expected no pending tasks after completing one-shot")
	}

	// Different mutation_id, same client_id: must not insert a new task instance.
	m2 := mutation("template.create", map[string]any{"client_id": "cid-once", "name": "Una vez"})
	if r := e.push(h, m2)[0]; status(r) != 201 {
		t.Fatalf("idempotent create failed: %v", r)
	}
	if len(e.templates(h)) != 1 {
		t.Fatalf("expected 1 template, got %d", len(e.templates(h)))
	}
	if len(e.pending(h)) != 0 {
		t.Fatalf("duplicate client_id recreated instance: %v", e.pending(h))
	}
}

func TestSyncPullRejectsNegativeSince(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.must(400, "GET", "/sync?since=-1", h.token, nil)
}

// ── Boundary validation & household membership ───────────────────────────────

func TestRuneLengthAndRecurrenceBoundaries(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")

	// 120 4-byte emojis = 480 bytes, 120 runes -> allowed.
	e.must(201, "POST", "/templates", h.token, map[string]any{
		"name":            strings.Repeat("🧹", 120),
		"recurrence_days": 1,
	})
	e.must(201, "POST", "/templates", h.token, map[string]any{
		"name":            "max-rec",
		"recurrence_days": 3650,
	})

	// Out-of-bounds values rejected.
	e.must(400, "POST", "/templates", h.token, map[string]any{
		"name": strings.Repeat("🧹", 121),
	})
	e.must(400, "POST", "/templates", h.token, map[string]any{
		"name":            "zero-rec",
		"recurrence_days": 0,
	})
	e.must(400, "POST", "/templates", h.token, map[string]any{
		"name":            "over-max-rec",
		"recurrence_days": 3651,
	})
}

func TestJoinRegenerateInviteAndLeaveHousehold(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	me := e.must(200, "GET", "/me", h.token, nil)
	oldInvite := me["household"].(map[string]any)["invite_code"].(string)

	// Invalid invite rejected.
	e.must(404, "POST", "/households/join", "", map[string]any{"invite_code": "INVALID999", "name": "Intruder"})

	// Regenerating invite invalidates the old code and activates the new one.
	regen := e.must(200, "POST", fmt.Sprintf("/households/%d/regenerate-invite", h.hid), h.token, nil)
	newInvite := regen["invite_code"].(string)
	if newInvite == oldInvite {
		t.Fatalf("regenerated invite code did not change: %s", newInvite)
	}
	e.must(404, "POST", "/households/join", "", map[string]any{"invite_code": oldInvite, "name": "Late"})

	joined := e.must(201, "POST", "/households/join", "", map[string]any{"invite_code": newInvite, "name": "Ana"})
	anaID := int64(joined["person_id"].(float64))
	anaToken := joined["token"].(string)

	// Assign a template and task to Ana, then Ana leaves.
	e.newTemplate(h, map[string]any{"name": "Tarea Ana", "preferred_assignee_id": anaID})
	cursor := int64(e.pull(h, 0)["cursor"].(float64))
	e.must(200, "POST", fmt.Sprintf("/households/%d/leave", h.hid), anaToken, nil)

	// Ana's token is revoked, her task & template preferred assignee are cleared, and a tombstone is emitted.
	e.must(401, "GET", "/me", anaToken, nil)
	if got := e.pending(h)[0]["assigned_to_id"]; got != nil {
		t.Fatalf("task assigned_to_id should be cleared after leave, got %v", got)
	}
	if got := e.templates(h)[0]["preferred_assignee_id"]; got != nil {
		t.Fatalf("template preferred_assignee_id should be cleared after leave, got %v", got)
	}
	if !hasTombstone(e.pull(h, cursor), "person", anaID) {
		t.Fatalf("expected person tombstone for %d after leave", anaID)
	}
}

func TestSyncPushPartialBatchFailureAndIntraBatchDedupe(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	cursorBefore := int64(e.pull(h, 0)["cursor"].(float64))

	dup := mutation("template.create", map[string]any{"client_id": "batch-cid-1", "name": "Primera"})
	validAfter := mutation("template.create", map[string]any{"client_id": "batch-cid-2", "name": "Segunda"})

	resp := e.must(200, "POST", "/sync/mutations", h.token, map[string]any{
		"mutations": []map[string]any{
			{"mutation_id": "", "op": "template.create", "payload": map[string]any{"client_id": "missing-id", "name": "x"}},
			dup,
			mutation("task.update", "not-an-object"),
			dup,
			mutation("op.does_not_exist", map[string]any{}),
			validAfter,
		},
	})

	cursorAfter := int64(resp["cursor"].(float64))
	if cursorAfter <= cursorBefore {
		t.Fatalf("expected cursor to advance (%d -> %d)", cursorBefore, cursorAfter)
	}

	rawResults := resp["results"].([]any)
	wantStatuses := []int{400, 201, 400, 201, 400, 201}
	if len(rawResults) != len(wantStatuses) {
		t.Fatalf("expected %d results, got %d", len(wantStatuses), len(rawResults))
	}
	for i, want := range wantStatuses {
		r := rawResults[i].(map[string]any)
		if got := status(r); got != want {
			t.Errorf("result[%d]: status %d, want %d (%v)", i, got, want, r)
		}
	}

	first := rawResults[1].(map[string]any)
	second := rawResults[3].(map[string]any)
	if second["duplicate"] != true {
		t.Fatalf("expected intra-batch duplicate flag, got %v", second)
	}
	if fmt.Sprint(first["body"]) != fmt.Sprint(second["body"]) {
		t.Fatalf("expected identical body for intra-batch duplicate: %v vs %v", first["body"], second["body"])
	}

	if tpls := e.templates(h); len(tpls) != 2 {
		t.Fatalf("expected 2 templates persisted despite poisoned mutations, got %d", len(tpls))
	}
}

func TestSyncPersonUpdateAndDeleteLifecycle(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	anaID, _ := e.addPerson(h, "Ana")
	tpl := e.newTemplate(h, map[string]any{"name": "Tarea", "preferred_assignee_id": anaID})
	taskID := idOf(e.pending(h)[0])
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{"assigned_to_id": anaID})

	// Update Ana via sync (partial COALESCE), reject oversized emoji and missing person.
	res := e.push(h,
		mutation("person.update", map[string]any{"id": anaID, "name": "Ana Maria"}),
		mutation("person.update", map[string]any{"id": anaID, "avatar_emoji": strings.Repeat("a", 17)}),
		mutation("person.update", map[string]any{"id": 99999, "name": "Ghost"}),
		mutation("person.delete", map[string]any{"id": h.person}),
		mutation("person.delete", map[string]any{"id": 99999}),
	)
	want := []int{200, 400, 404, 400, 404}
	for i, w := range want {
		if got := status(res[i]); got != w {
			t.Errorf("mutation %d: status %d, want %d (%v)", i, got, w, res[i])
		}
	}

	cursor := int64(e.pull(h, 0)["cursor"].(float64))
	if r := e.push(h, mutation("person.delete", map[string]any{"id": anaID}))[0]; status(r) != 200 {
		t.Fatalf("person.delete via sync failed: %v", r)
	}

	if got := e.pending(h)[0]["assigned_to_id"]; got != nil {
		t.Fatalf("expected task unassigned after person.delete, got %v", got)
	}
	if got := e.templates(h)[0]["preferred_assignee_id"]; got != nil {
		t.Fatalf("expected template %d preferred assignee cleared, got %v", tpl, got)
	}
	if !hasTombstone(e.pull(h, cursor), "person", anaID) {
		t.Fatalf("expected person tombstone for %d after person.delete", anaID)
	}
}

func TestSyncTaskUpdateCoalesceAndValidation(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("A")
	e.newTemplate(h, map[string]any{"name": "Sync task"})
	taskID := idOf(e.pending(h)[0])
	targetDue := time.Date(2031, 1, 15, 18, 0, 0, 0, time.UTC)

	res := e.push(h,
		mutation("task.update", map[string]any{"id": taskID, "notes": "inicial", "due_at": targetDue}),
		mutation("task.update", map[string]any{"id": taskID, "due_at": targetDue.Add(24 * time.Hour)}),
		mutation("task.update", map[string]any{"id": taskID, "notes": strings.Repeat("n", 2001)}),
		mutation("task.update", map[string]any{"id": 99999, "notes": "missing"}),
	)
	want := []int{200, 200, 400, 404}
	for i, w := range want {
		if got := status(res[i]); got != w {
			t.Errorf("mutation %d: status %d, want %d (%v)", i, got, w, res[i])
		}
	}

	task := e.pending(h)[0]
	if task["notes"] != "inicial" {
		t.Fatalf("COALESCE should preserve notes on partial task.update, got %v", task["notes"])
	}
	if got := parseTime(t, task["due_at"]); !got.Equal(targetDue.Add(24 * time.Hour)) {
		t.Fatalf("due_at %v, want %v", got, targetDue.Add(24*time.Hour))
	}
}
