package server

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"net/http"
	"strconv"
	"time"

	"toka/internal/auth"
)

var (
	utf8BOM          = []byte{0xEF, 0xBB, 0xBF}
	historyCSVHeader = []string{"completed_at", "title", "status", "completed_by", "due_at", "on_time", "notes"}
)

type historyExportRow struct {
	completedAt time.Time
	title       string
	status      string
	completedBy string
	dueAt       time.Time
	notes       sql.NullString
}

func historyExportHandler(database *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hid, ok := auth.RequireAuth(w, r)
		if !ok {
			return
		}

		days := parseStatsDays(r.URL.Query().Get("days"))
		cutoff := time.Now().UTC().AddDate(0, 0, -days)

		tx, err := database.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()

		rows, err := tx.QueryContext(r.Context(), `
			SELECT ti.completed_at,
			       tt.name,
			       ti.status,
			       COALESCE(pc.name, 'Sin asignar') AS completed_by,
			       ti.due_at,
			       ti.notes
			FROM task_instances ti
			JOIN task_templates tt ON tt.id = ti.template_id AND tt.household_id = ti.household_id
			LEFT JOIN people pc ON pc.id = ti.completed_by_id AND pc.household_id = ti.household_id
			WHERE ti.household_id = ?
			  AND ti.status IN ('done', 'skipped')
			  AND ti.completed_at > ?
			ORDER BY ti.completed_at DESC, ti.id DESC
		`, hid, cutoff)
		if err != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		var entries []historyExportRow
		for rows.Next() {
			var row historyExportRow
			if err := rows.Scan(
				&row.completedAt,
				&row.title,
				&row.status,
				&row.completedBy,
				&row.dueAt,
				&row.notes,
			); err != nil {
				http.Error(w, `{"error":"scan error"}`, http.StatusInternalServerError)
				return
			}
			entries = append(entries, row)
		}
		if rows.Err() != nil {
			http.Error(w, `{"error":"db error"}`, http.StatusInternalServerError)
			return
		}

		var buf bytes.Buffer
		buf.Write(utf8BOM)
		cw := csv.NewWriter(&buf)
		cw.UseCRLF = true

		if err := cw.Write(historyCSVHeader); err != nil {
			http.Error(w, `{"error":"csv error"}`, http.StatusInternalServerError)
			return
		}

		for _, entry := range entries {
			onTime := ""
			if entry.status == "done" {
				onTime = strconv.FormatBool(!entry.completedAt.After(entry.dueAt))
			}
			record := []string{
				entry.completedAt.UTC().Format(time.RFC3339),
				entry.title,
				entry.status,
				entry.completedBy,
				entry.dueAt.UTC().Format(time.RFC3339),
				onTime,
				entry.notes.String,
			}
			if err := cw.Write(record); err != nil {
				http.Error(w, `{"error":"csv error"}`, http.StatusInternalServerError)
				return
			}
		}

		cw.Flush()
		if err := cw.Error(); err != nil {
			http.Error(w, `{"error":"csv error"}`, http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="toka-history.csv"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	})
}
