package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"toka/internal/auth"
)

const taskExportSchemaVersion = 1

type taskExportPayload struct {
	SchemaVersion int                `json:"schema_version"`
	ExportedAt    string             `json:"exported_at"`
	Household     taskExportHouse    `json:"household"`
	People        []taskExportPerson `json:"people"`
	Templates     []taskExportTpl    `json:"templates"`
	Tasks         []taskExportTask   `json:"tasks"`
}

type taskExportHouse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type taskExportPerson struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	AvatarEmoji string `json:"avatar_emoji"`
}

type taskExportTpl struct {
	ID                  int64   `json:"id"`
	Name                string  `json:"name"`
	Description         *string `json:"description"`
	RecurrenceDays      *int    `json:"recurrence_days"`
	PreferredAssigneeID *int64  `json:"preferred_assignee_id"`
	ReminderTimes       *string `json:"reminder_times"`
	IsActive            bool    `json:"is_active"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
}

type taskExportTask struct {
	ID              int64   `json:"id"`
	TemplateID      int64   `json:"template_id"`
	TemplateName    string  `json:"template_name"`
	Status          string  `json:"status"`
	DueAt           string  `json:"due_at"`
	AssignedToID    *int64  `json:"assigned_to_id"`
	AssignedToName  *string `json:"assigned_to_name"`
	CompletedByID   *int64  `json:"completed_by_id"`
	CompletedByName *string `json:"completed_by_name"`
	CompletedAt     *string `json:"completed_at"`
	Notes           *string `json:"notes"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

func nullableString(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func nullableInt64(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func nullableInt(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func nullableRFC3339(nt sql.NullTime) *string {
	if !nt.Valid {
		return nil
	}
	v := nt.Time.UTC().Format(time.RFC3339)
	return &v
}

func jsonExportHandler(database *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hid, ok := auth.RequireAuth(w, r)
		if !ok {
			return
		}

		tx, err := database.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()

		payload := taskExportPayload{
			SchemaVersion: taskExportSchemaVersion,
			ExportedAt:    time.Now().UTC().Format(time.RFC3339),
			People:        make([]taskExportPerson, 0),
			Templates:     make([]taskExportTpl, 0),
			Tasks:         make([]taskExportTask, 0),
		}

		if err := tx.QueryRowContext(r.Context(), `
			SELECT id, name FROM households WHERE id = ?
		`, hid).Scan(&payload.Household.ID, &payload.Household.Name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, `{"error":"household not found"}`, http.StatusNotFound)
				return
			}
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		peopleRows, err := tx.QueryContext(r.Context(), `
			SELECT id, name, color, avatar_emoji
			FROM people
			WHERE household_id = ?
			ORDER BY id ASC
		`, hid)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer peopleRows.Close()

		for peopleRows.Next() {
			var p taskExportPerson
			if err := peopleRows.Scan(&p.ID, &p.Name, &p.Color, &p.AvatarEmoji); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			payload.People = append(payload.People, p)
		}
		if peopleRows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		tplRows, err := tx.QueryContext(r.Context(), `
			SELECT id, name, description, recurrence_days, preferred_assignee_id,
			       reminder_times, is_active, created_at, updated_at
			FROM task_templates
			WHERE household_id = ?
			ORDER BY id ASC
		`, hid)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer tplRows.Close()

		for tplRows.Next() {
			var (
				t            taskExportTpl
				desc, rem    sql.NullString
				recur, pref  sql.NullInt64
				created, upd time.Time
			)
			if err := tplRows.Scan(&t.ID, &t.Name, &desc, &recur, &pref, &rem, &t.IsActive, &created, &upd); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			t.Description = nullableString(desc)
			t.RecurrenceDays = nullableInt(recur)
			t.PreferredAssigneeID = nullableInt64(pref)
			t.ReminderTimes = nullableString(rem)
			t.CreatedAt = created.UTC().Format(time.RFC3339)
			t.UpdatedAt = upd.UTC().Format(time.RFC3339)
			payload.Templates = append(payload.Templates, t)
		}
		if tplRows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		taskRows, err := tx.QueryContext(r.Context(), `
			SELECT ti.id, ti.template_id, tt.name, ti.status, ti.due_at,
			       ti.assigned_to_id, pa.name,
			       ti.completed_by_id, pc.name,
			       ti.completed_at, ti.notes, ti.created_at, ti.updated_at
			FROM task_instances ti
			JOIN task_templates tt ON tt.id = ti.template_id AND tt.household_id = ti.household_id
			LEFT JOIN people pa ON pa.id = ti.assigned_to_id AND pa.household_id = ti.household_id
			LEFT JOIN people pc ON pc.id = ti.completed_by_id AND pc.household_id = ti.household_id
			WHERE ti.household_id = ?
			ORDER BY ti.id ASC
		`, hid)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer taskRows.Close()

		for taskRows.Next() {
			var (
				t                      taskExportTask
				due, created, upd      time.Time
				assignedID, compID     sql.NullInt64
				assignedName, compName sql.NullString
				compAt                 sql.NullTime
				notes                  sql.NullString
			)
			if err := taskRows.Scan(
				&t.ID, &t.TemplateID, &t.TemplateName, &t.Status, &due,
				&assignedID, &assignedName,
				&compID, &compName,
				&compAt, &notes, &created, &upd,
			); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			t.DueAt = due.UTC().Format(time.RFC3339)
			t.AssignedToID = nullableInt64(assignedID)
			t.AssignedToName = nullableString(assignedName)
			t.CompletedByID = nullableInt64(compID)
			t.CompletedByName = nullableString(compName)
			t.CompletedAt = nullableRFC3339(compAt)
			t.Notes = nullableString(notes)
			t.CreatedAt = created.UTC().Format(time.RFC3339)
			t.UpdatedAt = upd.UTC().Format(time.RFC3339)
			payload.Tasks = append(payload.Tasks, t)
		}
		if taskRows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			http.Error(w, `{"error":"json error"}`, http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="toka-tasks-export.json"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	})
}
