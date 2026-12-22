package server_test

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

var (
	wantUTF8BOM   = []byte{0xEF, 0xBB, 0xBF}
	wantCSVHeader = []string{"completed_at", "title", "status", "completed_by", "due_at", "on_time", "notes"}
)

func (e *env) getHistoryCSV(token, query string) (int, http.Header, []byte) {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.srv.URL+"/tasks/history.csv"+query, nil)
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

func parseCSVResponse(t *testing.T, headers http.Header, body []byte) [][]string {
	t.Helper()
	if got := headers.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type: got %q, want %q", got, "text/csv; charset=utf-8")
	}
	if got := headers.Get("Content-Disposition"); got != `attachment; filename="toka-history.csv"` {
		t.Fatalf("Content-Disposition: got %q, want %q", got, `attachment; filename="toka-history.csv"`)
	}
	if !bytes.HasPrefix(body, wantUTF8BOM) {
		t.Fatalf("CSV response missing UTF-8 BOM prefix: got %x", body[:min(len(body), 6)])
	}
	if !bytes.Contains(body, []byte("\r\n")) {
		t.Fatalf("CSV response missing CRLF (RFC 4180) line ending: %q", string(body))
	}
	withoutBOM := body[len(wantUTF8BOM):]
	r := csv.NewReader(bytes.NewReader(withoutBOM))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("failed to parse CSV: %v\nraw: %q", err, string(withoutBOM))
	}
	return records
}

func TestHistoryCSVRequiresAuth(t *testing.T) {
	e := newEnv(t)
	if code, _, _ := e.getHistoryCSV("", ""); code != 401 {
		t.Fatalf("GET /tasks/history.csv without token: got %d, want 401", code)
	}
	if code, _, _ := e.getHistoryCSV("invalid-token", "?days=7"); code != 401 {
		t.Fatalf("GET /tasks/history.csv with invalid token: got %d, want 401", code)
	}
}

func TestHistoryCSVEmptyHousehold(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Empty")

	code, hdr, body := e.getHistoryCSV(h.token, "")
	if code != 200 {
		t.Fatalf("status: got %d, want 200 (body %q)", code, string(body))
	}
	records := parseCSVResponse(t, hdr, body)
	if len(records) != 1 {
		t.Fatalf("rows: got %d, want 1 header row (%v)", len(records), records)
	}
	if !reflect.DeepEqual(records[0], wantCSVHeader) {
		t.Fatalf("header: got %v, want %v", records[0], wantCSVHeader)
	}
}

func TestHistoryCSVEscapingAndOnTime(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Escape")

	now := time.Now().UTC().Truncate(time.Second)

	specialTitle := "Limpiar, \"cocina\" y\nbano"
	specialNotes := "Nota con, coma, \"comillas\"\ny salto\r\nde linea"
	lateTitle := "Pagar cuentas"
	skipTitle := "Regar plantas"

	e.newTemplate(h, map[string]any{"name": specialTitle})
	e.newTemplate(h, map[string]any{"name": lateTitle})
	e.newTemplate(h, map[string]any{"name": skipTitle})

	taskByName := make(map[string]int64)
	for _, task := range e.pending(h) {
		taskByName[task["template_name"].(string)] = idOf(task)
	}

	specialDue := now.Add(-1 * 24 * time.Hour)
	specialCompleted := now.Add(-2 * 24 * time.Hour) // on time
	lateDue := now.Add(-5 * 24 * time.Hour)
	lateCompleted := now.Add(-3 * 24 * time.Hour) // late
	skipDue := now.Add(-4 * 24 * time.Hour)
	skipCompleted := now.Add(-1 * 24 * time.Hour) // skipped

	setDue := func(name string, due time.Time) {
		t.Helper()
		e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskByName[name]), h.token, map[string]any{
			"due_at": due.UTC().Format(time.RFC3339),
		})
	}
	setDue(specialTitle, specialDue)
	setDue(lateTitle, lateDue)
	setDue(skipTitle, skipDue)

	res := e.push(h,
		mutation("task.complete", map[string]any{
			"id":           taskByName[specialTitle],
			"completed_at": specialCompleted,
			"notes":        specialNotes,
		}),
		mutation("task.complete", map[string]any{
			"id":           taskByName[lateTitle],
			"completed_at": lateCompleted,
		}),
		mutation("task.skip", map[string]any{
			"id":           taskByName[skipTitle],
			"completed_at": skipCompleted,
		}),
	)
	for i, r := range res {
		if status(r) != 200 {
			t.Fatalf("mutation %d failed: %v", i, r)
		}
	}

	code, hdr, body := e.getHistoryCSV(h.token, "")
	if code != 200 {
		t.Fatalf("status: got %d, want 200 (body %q)", code, string(body))
	}
	records := parseCSVResponse(t, hdr, body)
	if len(records) != 4 {
		t.Fatalf("rows: got %d, want 4 (%v)", len(records), records)
	}
	if !reflect.DeepEqual(records[0], wantCSVHeader) {
		t.Fatalf("header: got %v, want %v", records[0], wantCSVHeader)
	}

	// Ordered by completed_at DESC: skip (-1d), special (-2d), late (-3d).
	wantSkip := []string{
		skipCompleted.Format(time.RFC3339),
		skipTitle,
		"skipped",
		"Admin Escape",
		skipDue.Format(time.RFC3339),
		"",
		"",
	}
	// Note: encoding/csv.NewReader normalizes \r\n inside quoted fields to \n per Go stdlib contract.
	wantSpecialNotes := strings.ReplaceAll(specialNotes, "\r\n", "\n")
	wantSpecial := []string{
		specialCompleted.Format(time.RFC3339),
		specialTitle,
		"done",
		"Admin Escape",
		specialDue.Format(time.RFC3339),
		"true",
		wantSpecialNotes,
	}
	wantLate := []string{
		lateCompleted.Format(time.RFC3339),
		lateTitle,
		"done",
		"Admin Escape",
		lateDue.Format(time.RFC3339),
		"false",
		"",
	}

	if !reflect.DeepEqual(records[1], wantSkip) {
		t.Errorf("row[1] (skip):\n got: %#v\nwant: %#v", records[1], wantSkip)
	}
	if !reflect.DeepEqual(records[2], wantSpecial) {
		t.Errorf("row[2] (special):\n got: %#v\nwant: %#v", records[2], wantSpecial)
	}
	if !reflect.DeepEqual(records[3], wantLate) {
		t.Errorf("row[3] (late):\n got: %#v\nwant: %#v", records[3], wantLate)
	}

	// Verify raw RFC 4180 quoting in the wire payload for commas, doubled quotes, and newlines.
	// With csv.Writer.UseCRLF = true, Go emits CRLF for both record terminators and embedded newlines.
	raw := string(body[len(wantUTF8BOM):])
	if !strings.Contains(raw, `"Limpiar, ""cocina"" y`+"\r\n"+`bano"`) {
		t.Errorf("raw CSV missing properly quoted title: %q", raw)
	}
	if !strings.Contains(raw, `"Nota con, coma, ""comillas""`+"\r\n"+`y salto`+"\r\n"+`de linea"`) {
		t.Errorf("raw CSV missing properly quoted notes: %q", raw)
	}
}

func TestHistoryCSVDeletedPersonAndTemplate(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("People")
	ghostID, ghostToken := e.addPerson(h, "Ghost")
	ghost := house{token: ghostToken, person: ghostID, hid: h.hid}

	tplID := e.newTemplate(h, map[string]any{"name": "Temporal"})
	taskID := idOf(e.pending(h)[0])
	completedAt := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	dueAt := completedAt.Add(1 * time.Hour)

	e.must(200, "PATCH", fmt.Sprintf("/tasks/%d", taskID), h.token, map[string]any{
		"due_at": dueAt.Format(time.RFC3339),
	})
	res := e.push(ghost, mutation("task.complete", map[string]any{
		"id":           taskID,
		"completed_at": completedAt,
		"notes":        "hecho por ghost",
	}))
	if status(res[0]) != 200 {
		t.Fatalf("complete failed: %v", res[0])
	}

	// Deleting Ghost clears completed_by_id; deleting template sets is_active = false.
	e.must(200, "DELETE", fmt.Sprintf("/people/%d", ghostID), h.token, nil)
	e.must(204, "DELETE", fmt.Sprintf("/templates/%d", tplID), h.token, nil)

	code, hdr, body := e.getHistoryCSV(h.token, "")
	if code != 200 {
		t.Fatalf("status: got %d, want 200", code)
	}
	records := parseCSVResponse(t, hdr, body)
	if len(records) != 2 {
		t.Fatalf("rows: got %d, want 2 (%v)", len(records), records)
	}

	want := []string{
		completedAt.Format(time.RFC3339),
		"Temporal",
		"done",
		"Sin asignar",
		dueAt.Format(time.RFC3339),
		"true",
		"hecho por ghost",
	}
	if !reflect.DeepEqual(records[1], want) {
		t.Fatalf("row[1]:\n got: %#v\nwant: %#v", records[1], want)
	}
}

func TestHistoryCSVHouseholdIsolation(t *testing.T) {
	e := newEnv(t)
	a, b := e.newHouse("A"), e.newHouse("B")

	e.newTemplate(a, map[string]any{"name": "secret-task"})
	taskID := idOf(e.pending(a)[0])
	e.must(200, "POST", fmt.Sprintf("/tasks/%d/complete", taskID), a.token, map[string]any{
		"notes": "solo hogar A",
	})

	codeA, hdrA, bodyA := e.getHistoryCSV(a.token, "")
	if codeA != 200 {
		t.Fatalf("house A status: got %d, want 200", codeA)
	}
	recA := parseCSVResponse(t, hdrA, bodyA)
	if len(recA) != 2 || recA[1][1] != "secret-task" {
		t.Fatalf("house A CSV unexpected: %v", recA)
	}

	codeB, hdrB, bodyB := e.getHistoryCSV(b.token, "")
	if codeB != 200 {
		t.Fatalf("house B status: got %d, want 200", codeB)
	}
	recB := parseCSVResponse(t, hdrB, bodyB)
	if len(recB) != 1 {
		t.Fatalf("house B leaked house A data: %v", recB)
	}
}

func TestHistoryCSVDaysBounds(t *testing.T) {
	e := newEnv(t)
	h := e.newHouse("Window")
	now := time.Now().UTC().Truncate(time.Second)

	e.newTemplate(h, map[string]any{"name": "within-30d"})
	e.newTemplate(h, map[string]any{"name": "between-30-and-60d"})
	e.newTemplate(h, map[string]any{"name": "beyond-3650d"})

	byName := make(map[string]int64)
	for _, task := range e.pending(h) {
		byName[task["template_name"].(string)] = idOf(task)
	}

	res := e.push(h,
		mutation("task.complete", map[string]any{"id": byName["within-30d"], "completed_at": now.Add(-10 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": byName["between-30-and-60d"], "completed_at": now.Add(-45 * 24 * time.Hour)}),
		mutation("task.complete", map[string]any{"id": byName["beyond-3650d"], "completed_at": now.AddDate(0, 0, -3700)}),
	)
	for i, r := range res {
		if status(r) != 200 {
			t.Fatalf("mutation %d failed: %v", i, r)
		}
	}

	cases := []struct {
		query      string
		wantTitles []string
	}{
		{"", []string{"within-30d"}},
		{"?days=abc", []string{"within-30d"}},
		{"?days=0", []string{"within-30d"}},
		{"?days=-10", []string{"within-30d"}},
		{"?days=60", []string{"within-30d", "between-30-and-60d"}},
		{"?days=99999", []string{"within-30d", "between-30-and-60d"}}, // capped at 3650
	}

	for _, tc := range cases {
		code, hdr, body := e.getHistoryCSV(h.token, tc.query)
		if code != 200 {
			t.Fatalf("%q: status %d, want 200", tc.query, code)
		}
		records := parseCSVResponse(t, hdr, body)
		gotTitles := make([]string, 0, len(records)-1)
		for _, rec := range records[1:] {
			gotTitles = append(gotTitles, rec[1])
		}
		if !reflect.DeepEqual(gotTitles, tc.wantTitles) {
			t.Errorf("%q: titles got %v, want %v", tc.query, gotTitles, tc.wantTitles)
		}
	}
}
