package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func (e *env) getTasksExportJSON(token string) (int, http.Header, []byte) {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.srv.URL+"/tasks/export.json", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, body
}

func decodeExportJSON(t *testing.T, hdr http.Header, body []byte) map[string]any {
	t.Helper()
	if got := hdr.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type: got %q, want %q", got, "application/json; charset=utf-8")
	}
	if got := hdr.Get("Content-Disposition"); got != `attachment; filename="toka-tasks-export.json"` {
		t.Fatalf("Content-Disposition: got %q, want %q", got, `attachment; filename="toka-tasks-export.json"`)
	}
	if got := hdr.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options: got %q, want %q", got, "nosniff")
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, string(body))
	}
	return out
}

func TestTasksExportJSONRequiresAuth(t *testing.T) {
	e := newEnv(t)
	if code, _, _ := e.getTasksExportJSON(""); code != 401 {
		t.Fatalf("GET /tasks/export.json without token: got %d, want 401", code)
	}
	if code, _, _ := e.getTasksExportJSON("invalid-token"); code != 401 {
		t.Fatalf("GET /tasks/export.json with invalid token: got %d, want 401", code)
	}
}

func TestTasksExportJSONEmptyHousehold(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Empty")

	code, hdr, body := e.getTasksExportJSON(h.token)
	if code != 200 {
		t.Fatalf("status: got %d, want 200 (body %s)", code, string(body))
	}
	doc := decodeExportJSON(t, hdr, body)

	if int(doc["schema_version"].(float64)) != 1 {
		t.Fatalf("schema_version: got %v, want 1", doc["schema_version"])
	}
	if _, err := time.Parse(time.RFC3339, doc["exported_at"].(string)); err != nil {
		t.Fatalf("exported_at not RFC3339: %v (%v)", doc["exported_at"], err)
	}
	houseObj := doc["household"].(map[string]any)
	if int64(houseObj["id"].(float64)) != h.hid || houseObj["name"] != "Empty" {
		t.Fatalf("household unexpected: %v", houseObj)
	}

	people, ok := doc["people"].([]any)
	if !ok || len(people) != 1 {
		t.Fatalf("people: got %#v, want 1 admin", doc["people"])
	}
	p0 := people[0].(map[string]any)
	if _, leaked := p0["token_hash"]; leaked {
		t.Fatalf("token_hash must not be exported: %v", p0)
	}
	if _, leaked := houseObj["invite_code"]; leaked {
		t.Fatalf("invite_code must not be exported: %v", houseObj)
	}

	templates, ok := doc["templates"].([]any)
	if !ok || len(templates) != 0 {
		t.Fatalf("templates: got %#v, want empty array []", doc["templates"])
	}
	tasks, ok := doc["tasks"].([]any)
	if !ok || len(tasks) != 0 {
		t.Fatalf("tasks: got %#v, want empty array []", doc["tasks"])
	}
}

func TestTasksExportJSONShapeOrderingAndNoEscaping(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	anaID, anaToken := e.addPerson(h, "Ana")
	ana := house{token: anaToken, person: anaID, hid: h.hid}
	ghostID, ghostToken := e.addPerson(h, "Ghost")
	ghost := house{token: ghostToken, person: ghostID, hid: h.hid}

	now := time.Now().UTC().Truncate(time.Second)

	tplDoneID := e.newTemplate(h, map[string]any{
		"name":                  "Platos & vasos <cocina>",
		"description":           "Usar jabon neutro",
		"recurrence_days":       2,
		"preferred_assignee_id": anaID,
		"reminder_times":        "09:00,21:00",
	})
	tplSkipID := e.newTemplate(h, map[string]any{
		"name": "Plantas",
	})
	tplRetiredID := e.newTemplate(h, map[string]any{
		"name": "Temporal",
	})

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}
	doneTaskID := byName["Platos & vasos <cocina>"]
	skipTaskID := byName["Plantas"]
	retiredTaskID := byName["Temporal"]

	// Set explicit due date on the done task and resolve done/skip/retired tasks.
	dueAt := now.Add(24 * time.Hour)
	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", doneTaskID), h.token, map[string]any{
		"due_at": dueAt.Format(time.RFC3339),
	})
	doneAt := now.Add(-2 * time.Hour)
	skipAt := now.Add(-1 * time.Hour)

	res := e.push(ana,
		mutation("task.complete", map[string]any{
			"id":           doneTaskID,
			"completed_at": doneAt,
			"notes":        "listo & seco > brillante",
		}),
	)
	if status(res[0]) != 200 {
		t.Fatalf("complete failed: %v", res[0])
	}
	res = e.push(ghost,
		mutation("task.skip", map[string]any{
			"id":           skipTaskID,
			"completed_at": skipAt,
		}),
		mutation("task.complete", map[string]any{
			"id":           retiredTaskID,
			"completed_at": doneAt,
		}),
	)
	for i, r := range res {
		if status(r) != 200 {
			t.Fatalf("ghost mutation %d failed: %v", i, r)
		}
	}

	// Delete Ghost and retire Temporal template; historical tasks must stay in export.
	e.must(200, "DELETE", fmt.Sprintf("/people/%d", ghostID), h.token, nil)
	e.must(204, "DELETE", fmt.Sprintf("/templates/%d", tplRetiredID), h.token, nil)

	code, hdr, body := e.getTasksExportJSON(h.token)
	if code != 200 {
		t.Fatalf("status: got %d, want 200 (body %s)", code, string(body))
	}
	if !strings.Contains(string(body), "Platos & vasos <cocina>") {
		t.Fatalf("expected raw JSON without HTML escaping of &, <, >; got:\n%s", string(body))
	}
	if strings.Contains(string(body), "token_hash") || strings.Contains(string(body), "invite_code") {
		t.Fatalf("secret field leaked in export JSON")
	}

	doc := decodeExportJSON(t, hdr, body)

	// People ordered by id ASC (Ghost was deleted).
	people := doc["people"].([]any)
	if len(people) != 2 {
		t.Fatalf("people len: got %d, want 2", len(people))
	}
	if int64(people[0].(map[string]any)["id"].(float64)) != h.person ||
		int64(people[1].(map[string]any)["id"].(float64)) != anaID {
		t.Fatalf("people not ordered by id ASC: %v", people)
	}

	// Templates include retired template, ordered by id ASC.
	templates := doc["templates"].([]any)
	if len(templates) != 3 {
		t.Fatalf("templates len: got %d, want 3", len(templates))
	}
	t0 := templates[0].(map[string]any)
	if int64(t0["id"].(float64)) != tplDoneID || t0["is_active"] != true ||
		t0["description"] != "Usar jabon neutro" || int(t0["recurrence_days"].(float64)) != 2 ||
		int64(t0["preferred_assignee_id"].(float64)) != anaID || t0["reminder_times"] != "09:00,21:00" {
		t.Fatalf("template[0] unexpected: %v", t0)
	}
	t1 := templates[1].(map[string]any)
	if int64(t1["id"].(float64)) != tplSkipID || t1["recurrence_days"] != nil {
		t.Fatalf("template[1] unexpected: %v", t1)
	}
	t2 := templates[2].(map[string]any)
	if int64(t2["id"].(float64)) != tplRetiredID || t2["is_active"] != false {
		t.Fatalf("template[2] (retired) unexpected: %v", t2)
	}

	// Tasks include done, skipped, retired-template done, and generated pending recurrence (id ASC).
	tasks := doc["tasks"].([]any)
	if len(tasks) != 4 {
		t.Fatalf("tasks len: got %d, want 4 (%v)", len(tasks), tasks)
	}
	var prevID int64
	byTaskID := make(map[int64]map[string]any, len(tasks))
	for _, raw := range tasks {
		tk := raw.(map[string]any)
		id := idOf(tk)
		if id <= prevID {
			t.Fatalf("tasks not strictly ordered by id ASC: %d after %d", id, prevID)
		}
		prevID = id
		byTaskID[id] = tk
	}

	gotDone := byTaskID[doneTaskID]
	if gotDone["status"] != "done" || gotDone["template_name"] != "Platos & vasos <cocina>" ||
		int64(gotDone["completed_by_id"].(float64)) != anaID || gotDone["completed_by_name"] != "Ana" ||
		gotDone["completed_at"] != doneAt.Format(time.RFC3339) || gotDone["due_at"] != dueAt.Format(time.RFC3339) ||
		gotDone["notes"] != "listo & seco > brillante" {
		t.Fatalf("done task unexpected: %v", gotDone)
	}

	gotSkip := byTaskID[skipTaskID]
	if gotSkip["status"] != "skipped" || gotSkip["completed_by_id"] != nil || gotSkip["completed_by_name"] != nil ||
		gotSkip["completed_at"] != skipAt.Format(time.RFC3339) {
		t.Fatalf("skipped task (deleted person) unexpected: %v", gotSkip)
	}

	gotRetired := byTaskID[retiredTaskID]
	if gotRetired["status"] != "done" || gotRetired["template_name"] != "Temporal" {
		t.Fatalf("retired template task unexpected: %v", gotRetired)
	}

	// The 4th task is the pending next occurrence generated by the recurring template.
	nextTask := tasks[3].(map[string]any)
	if nextTask["status"] != "pending" || nextTask["completed_at"] != nil || nextTask["completed_by_id"] != nil ||
		int64(nextTask["assigned_to_id"].(float64)) != anaID || nextTask["assigned_to_name"] != "Ana" {
		t.Fatalf("generated pending task unexpected: %v", nextTask)
	}
}

func TestTasksExportJSONHouseholdIsolation(t *testing.T) {
	e := newEnv(t)
	a, b := e.newHouse("A"), e.newHouse("B")

	e.newTemplate(a, map[string]any{"name": "secret-A"})
	e.newTemplate(b, map[string]any{"name": "public-B"})

	codeB, hdrB, bodyB := e.getTasksExportJSON(b.token)
	if codeB != 200 {
		t.Fatalf("house B status: got %d, want 200", codeB)
	}
	if strings.Contains(string(bodyB), "secret-A") {
		t.Fatalf("house B export leaked house A data:\n%s", string(bodyB))
	}
	docB := decodeExportJSON(t, hdrB, bodyB)
	if len(docB["templates"].([]any)) != 1 || len(docB["tasks"].([]any)) != 1 {
		t.Fatalf("house B export unexpected counts: templates=%v tasks=%v", docB["templates"], docB["tasks"])
	}
	if docB["templates"].([]any)[0].(map[string]any)["name"] != "public-B" {
		t.Fatalf("house B template unexpected: %v", docB["templates"])
	}
}
