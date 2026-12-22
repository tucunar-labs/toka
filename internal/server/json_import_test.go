package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func (e *env) postTasksImportJSON(query, token string, rawBody []byte) (int, http.Header, []byte) {
	e.t.Helper()
	path := "/tasks/import.json"
	if query != "" {
		path += "?" + query
	}
	req, err := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(rawBody))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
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

type importDryRunBody struct {
	Valid  bool `json:"valid"`
	DryRun bool `json:"dry_run"`
	Counts struct {
		People    int `json:"people"`
		Templates int `json:"templates"`
		Tasks     int `json:"tasks"`
	} `json:"counts"`
	Errors []string `json:"errors"`
}

func decodeImportDryRun(t *testing.T, hdr http.Header, body []byte) importDryRunBody {
	t.Helper()
	if got := hdr.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type: got %q, want %q", got, "application/json; charset=utf-8")
	}
	if got := hdr.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options: got %q, want %q", got, "nosniff")
	}
	var out importDryRunBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, string(body))
	}
	if out.Errors == nil {
		t.Fatalf("errors must be a JSON array, not null (raw: %s)", string(body))
	}
	return out
}

func minimalValidImportPayload() map[string]any {
	ts := time.Now().UTC().Format(time.RFC3339)
	return map[string]any{
		"schema_version": 1,
		"exported_at":    ts,
		"household": map[string]any{
			"id":   1,
			"name": "Casa",
		},
		"people": []any{
			map[string]any{"id": 1, "name": "Ana", "color": "#a78bfa", "avatar_emoji": "🐣"},
		},
		"templates": []any{
			map[string]any{
				"id":                    1,
				"name":                  "Platos",
				"description":           nil,
				"recurrence_days":       2,
				"preferred_assignee_id": 1,
				"reminder_times":        nil,
				"is_active":             true,
				"created_at":            ts,
				"updated_at":            ts,
			},
		},
		"tasks": []any{
			map[string]any{
				"id":                1,
				"template_id":       1,
				"template_name":     "Platos",
				"status":            "pending",
				"due_at":            ts,
				"assigned_to_id":    1,
				"assigned_to_name":  "Ana",
				"completed_by_id":   nil,
				"completed_by_name": nil,
				"completed_at":      nil,
				"notes":             nil,
				"created_at":        ts,
				"updated_at":        ts,
			},
		},
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTasksImportJSONRequiresAuth(t *testing.T) {
	e := newEnv(t)
	body := mustMarshal(t, minimalValidImportPayload())
	if code, _, _ := e.postTasksImportJSON("dry_run=true", "", body); code != 401 {
		t.Fatalf("POST /tasks/import.json without token: got %d, want 401", code)
	}
	if code, _, _ := e.postTasksImportJSON("dry_run=true", "invalid-token", body); code != 401 {
		t.Fatalf("POST /tasks/import.json with invalid token: got %d, want 401", code)
	}
}

func TestTasksImportJSONRequiresDryRunTrue(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	body := mustMarshal(t, minimalValidImportPayload())

	for _, q := range []string{"", "dry_run=", "dry_run=false", "dry_run=1", "dry_run=TRUE", "dry_run=true&dry_run=false"} {
		code, hdr, raw := e.postTasksImportJSON(q, h.token, body)
		if code != 400 {
			t.Fatalf("query %q: got %d, want 400 (body %s)", q, code, string(raw))
		}
		if got := hdr.Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Fatalf("query %q: Content-Type got %q, want json", q, got)
		}
		var errObj map[string]any
		if err := json.Unmarshal(raw, &errObj); err != nil || errObj["error"] == "" {
			t.Fatalf("query %q: expected JSON error object, got %s", q, string(raw))
		}
	}
}

func TestTasksImportJSONBadRequests(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")

	cases := []struct {
		name string
		body []byte
	}{
		{name: "empty body", body: []byte("")},
		{name: "whitespace only", body: []byte("   \n\t ")},
		{name: "null", body: []byte("null")},
		{name: "array", body: []byte("[]")},
		{name: "malformed json", body: []byte("{bad")},
		{name: "trailing garbage", body: append(mustMarshal(t, minimalValidImportPayload()), []byte(` {"extra":1}`)...)},
		{name: "unknown top-level field", body: []byte(`{"schema_version":1,"unknown_field":true}`)},
		{name: "oversized body", body: []byte(`{"schema_version":1,"household":{"id":1,"name":"` + strings.Repeat("a", (1<<20)+10) + `"}}`)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, hdr, raw := e.postTasksImportJSON("dry_run=true", h.token, tc.body)
			if code != 400 {
				t.Fatalf("got status %d, want 400 (body %s)", code, string(raw))
			}
			if got := hdr.Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Fatalf("Content-Type got %q, want json", got)
			}
			var errObj map[string]any
			if err := json.Unmarshal(raw, &errObj); err != nil || errObj["error"] == "" {
				t.Fatalf("expected JSON error object, got %s", string(raw))
			}
		})
	}
}

func TestTasksImportJSONRoundTripAndNoMutation(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	anaID, anaToken := e.addPerson(h, "Ana")
	ana := house{token: anaToken, person: anaID, hid: h.hid}

	tplID := e.newTemplate(h, map[string]any{
		"name":                  "Platos & vasos <cocina>",
		"recurrence_days":       2,
		"preferred_assignee_id": anaID,
	})
	_ = tplID
	pending := e.pending(h)
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending task, got %d", len(pending))
	}
	res := e.push(ana, mutation("task.complete", map[string]any{
		"id":           idOf(pending[0]),
		"completed_at": time.Now().UTC().Truncate(time.Second),
		"notes":        "listo",
	}))
	if status(res[0]) != 200 {
		t.Fatalf("complete failed: %v", res[0])
	}

	codeExp, _, exportedBefore := e.getTasksExportJSON(h.token)
	if codeExp != 200 {
		t.Fatalf("export status: got %d, want 200", codeExp)
	}

	codeImp, hdrImp, rawImp := e.postTasksImportJSON("dry_run=true", h.token, exportedBefore)
	if codeImp != 200 {
		t.Fatalf("import dry_run status: got %d, want 200 (body %s)", codeImp, string(rawImp))
	}
	got := decodeImportDryRun(t, hdrImp, rawImp)
	if !got.Valid || !got.DryRun {
		t.Fatalf("expected valid=true, dry_run=true; got %+v", got)
	}
	if got.Counts.People != 2 || got.Counts.Templates != 1 || got.Counts.Tasks != 2 {
		t.Fatalf("unexpected counts: %+v", got.Counts)
	}
	if len(got.Errors) != 0 {
		t.Fatalf("expected no errors, got %v", got.Errors)
	}

	// Ensure a valid import payload containing different household/data also leaves DB untouched.
	other := minimalValidImportPayload()
	other["household"] = map[string]any{"id": 999, "name": "Other"}
	other["people"] = []any{
		map[string]any{"id": 100, "name": "Intruder", "color": "#000000", "avatar_emoji": "👻"},
	}
	other["templates"].([]any)[0].(map[string]any)["preferred_assignee_id"] = 100
	other["tasks"].([]any)[0].(map[string]any)["assigned_to_id"] = 100

	codeOther, hdrOther, rawOther := e.postTasksImportJSON("dry_run=true", h.token, mustMarshal(t, other))
	if codeOther != 200 {
		t.Fatalf("other import dry_run status: got %d, want 200", codeOther)
	}
	if !decodeImportDryRun(t, hdrOther, rawOther).Valid {
		t.Fatalf("expected other payload valid, got %s", string(rawOther))
	}

	// Compare DB export snapshot before vs after (ignoring exported_at timestamp).
	codeExpAfter, _, exportedAfter := e.getTasksExportJSON(h.token)
	if codeExpAfter != 200 {
		t.Fatalf("export after status: got %d, want 200", codeExpAfter)
	}
	var beforeMap, afterMap map[string]any
	if err := json.Unmarshal(exportedBefore, &beforeMap); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(exportedAfter, &afterMap); err != nil {
		t.Fatal(err)
	}
	delete(beforeMap, "exported_at")
	delete(afterMap, "exported_at")
	if string(mustMarshal(t, beforeMap)) != string(mustMarshal(t, afterMap)) {
		t.Fatalf("DB state changed after dry_run import!\nbefore: %v\nafter:  %v", beforeMap, afterMap)
	}
}

func TestTasksImportJSONValidationErrors(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	ts := time.Now().UTC().Format(time.RFC3339)

	cases := []struct {
		name     string
		mutate   func(map[string]any)
		wantErrs []string
	}{
		{
			name: "invalid schema version",
			mutate: func(p map[string]any) {
				p["schema_version"] = 2
			},
			wantErrs: []string{"schema_version must be 1 (got 2)"},
		},
		{
			name: "missing required top-level fields",
			mutate: func(p map[string]any) {
				delete(p, "exported_at")
				p["household"] = map[string]any{"id": 0, "name": "  "}
				p["people"] = nil
				p["templates"] = nil
				p["tasks"] = nil
			},
			wantErrs: []string{
				"exported_at is required",
				"household.id must be positive",
				"household.name is required",
				"people is required",
				"templates is required",
				"tasks is required",
			},
		},
		{
			name: "duplicate IDs across people, templates, tasks",
			mutate: func(p map[string]any) {
				p["people"] = append(p["people"].([]any),
					map[string]any{"id": 1, "name": "Dup Ana", "color": "#fff", "avatar_emoji": "🐱"})
				p["templates"] = append(p["templates"].([]any),
					map[string]any{"id": 1, "name": "Dup Tpl", "is_active": true, "created_at": ts, "updated_at": ts})
				p["tasks"] = append(p["tasks"].([]any),
					map[string]any{"id": 1, "template_id": 1, "template_name": "Platos", "status": "pending", "due_at": ts, "created_at": ts, "updated_at": ts})
			},
			wantErrs: []string{
				"people[1].id duplicate id 1",
				"templates[1].id duplicate id 1",
				"tasks[1].id duplicate id 1",
			},
		},
		{
			name: "dangling references",
			mutate: func(p map[string]any) {
				tpl := p["templates"].([]any)[0].(map[string]any)
				tpl["preferred_assignee_id"] = 99
				tk := p["tasks"].([]any)[0].(map[string]any)
				tk["template_id"] = 88
				tk["assigned_to_id"] = 77
				tk["completed_by_id"] = 66
			},
			wantErrs: []string{
				"templates[0].preferred_assignee_id 99 not found in people",
				"tasks[0].template_id 88 not found in templates",
				"tasks[0].assigned_to_id 77 not found in people",
				"tasks[0].completed_by_id 66 not found in people",
			},
		},
		{
			name: "invalid status and bad timestamps",
			mutate: func(p map[string]any) {
				tk := p["tasks"].([]any)[0].(map[string]any)
				tk["status"] = "archived"
				tk["due_at"] = "not-a-date"
				tk["completed_at"] = "also-bad"
				tpl := p["templates"].([]any)[0].(map[string]any)
				tpl["recurrence_days"] = 0
				tpl["name"] = ""
			},
			wantErrs: []string{
				"templates[0].name is required",
				"templates[0].recurrence_days must be positive",
				`tasks[0].status "archived" is invalid`,
				"tasks[0].due_at must be RFC3339 timestamp",
				"tasks[0].completed_at must be RFC3339 timestamp",
			},
		},
		{
			name: "missing entity required fields",
			mutate: func(p map[string]any) {
				p["people"] = []any{map[string]any{"id": 0, "name": ""}}
				p["templates"] = []any{map[string]any{"id": 0, "name": "T", "created_at": "", "updated_at": ts}}
				p["tasks"] = []any{map[string]any{"id": 0, "template_id": 0, "template_name": "", "status": "done", "due_at": ts, "created_at": ts, "updated_at": ""}}
			},
			wantErrs: []string{
				"people[0].id must be positive",
				"people[0].name is required",
				"templates[0].id must be positive",
				"templates[0].created_at is required",
				"tasks[0].id must be positive",
				"tasks[0].template_id must be positive",
				"tasks[0].template_name is required",
				"tasks[0].updated_at is required",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := minimalValidImportPayload()
			tc.mutate(payload)
			code, hdr, raw := e.postTasksImportJSON("dry_run=true", h.token, mustMarshal(t, payload))
			if code != 200 {
				t.Fatalf("status: got %d, want 200 (body %s)", code, string(raw))
			}
			res := decodeImportDryRun(t, hdr, raw)
			if res.Valid || !res.DryRun {
				t.Fatalf("expected valid=false, dry_run=true; got %+v", res)
			}
			joined := strings.Join(res.Errors, "\n")
			for _, want := range tc.wantErrs {
				if !strings.Contains(joined, want) {
					t.Errorf("missing expected error %q in:\n%s", want, joined)
				}
			}
		})
	}

	// Confirm the household created for these validation requests is completely unchanged.
	codeExp, _, exported := e.getTasksExportJSON(h.token)
	if codeExp != 200 {
		t.Fatalf("export status: got %d, want 200", codeExp)
	}
	var doc map[string]any
	if err := json.Unmarshal(exported, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc["people"].([]any)) != 1 || len(doc["templates"].([]any)) != 0 || len(doc["tasks"].([]any)) != 0 {
		t.Fatalf("expected untouched household, got %s", string(exported))
	}
}

func TestTasksImportJSONInvalidCountsStillReported(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Casa")
	payload := minimalValidImportPayload()
	payload["schema_version"] = 99

	code, hdr, raw := e.postTasksImportJSON("dry_run=true", h.token, mustMarshal(t, payload))
	if code != 200 {
		t.Fatalf("status: got %d, want 200", code)
	}
	res := decodeImportDryRun(t, hdr, raw)
	if res.Valid || !res.DryRun {
		t.Fatalf("expected valid=false, dry_run=true; got %+v", res)
	}
	if res.Counts.People != 1 || res.Counts.Templates != 1 || res.Counts.Tasks != 1 {
		t.Fatalf("expected counts {1,1,1}, got %+v", res.Counts)
	}
	if fmt.Sprint(res.Errors) != "[schema_version must be 1 (got 99)]" {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
}
