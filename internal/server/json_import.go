package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"toka/internal/auth"
)

// maxTaskImportBodyBytes matches the server middleware body limit (1 MiB in server.go)
// and is enforced directly in the handler so loopback/test requests cannot bypass it.
const maxTaskImportBodyBytes = 1 << 20

type taskImportCounts struct {
	People    int `json:"people"`
	Templates int `json:"templates"`
	Tasks     int `json:"tasks"`
}

type taskImportDryRunResponse struct {
	Valid  bool             `json:"valid"`
	DryRun bool             `json:"dry_run"`
	Counts taskImportCounts `json:"counts"`
	Errors []string         `json:"errors"`
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		http.Error(w, `{"error":"json error"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSONResponse(w, status, map[string]string{"error": msg})
}

func isValidTaskStatus(status string) bool {
	switch status {
	case "pending", "done", "skipped":
		return true
	default:
		return false
	}
}

func validateRFC3339Field(errs *[]string, field, value string) {
	if strings.TrimSpace(value) == "" {
		*errs = append(*errs, field+" is required")
		return
	}
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		*errs = append(*errs, fmt.Sprintf("%s must be RFC3339 timestamp", field))
	}
}

func validateTaskExportPayload(p taskExportPayload) taskImportDryRunResponse {
	errs := make([]string, 0)

	if p.SchemaVersion != taskExportSchemaVersion {
		errs = append(errs, fmt.Sprintf("schema_version must be %d (got %d)", taskExportSchemaVersion, p.SchemaVersion))
	}
	validateRFC3339Field(&errs, "exported_at", p.ExportedAt)

	if p.Household.ID <= 0 {
		errs = append(errs, "household.id must be positive")
	}
	if strings.TrimSpace(p.Household.Name) == "" {
		errs = append(errs, "household.name is required")
	}

	if p.People == nil {
		errs = append(errs, "people is required")
	}
	if p.Templates == nil {
		errs = append(errs, "templates is required")
	}
	if p.Tasks == nil {
		errs = append(errs, "tasks is required")
	}

	seenPeople := make(map[int64]struct{}, len(p.People))
	for i, person := range p.People {
		prefix := fmt.Sprintf("people[%d]", i)
		if person.ID <= 0 {
			errs = append(errs, prefix+".id must be positive")
		} else if _, dup := seenPeople[person.ID]; dup {
			errs = append(errs, fmt.Sprintf("%s.id duplicate id %d", prefix, person.ID))
		} else {
			seenPeople[person.ID] = struct{}{}
		}
		if strings.TrimSpace(person.Name) == "" {
			errs = append(errs, prefix+".name is required")
		}
	}

	seenTemplates := make(map[int64]struct{}, len(p.Templates))
	for i, tpl := range p.Templates {
		prefix := fmt.Sprintf("templates[%d]", i)
		if tpl.ID <= 0 {
			errs = append(errs, prefix+".id must be positive")
		} else if _, dup := seenTemplates[tpl.ID]; dup {
			errs = append(errs, fmt.Sprintf("%s.id duplicate id %d", prefix, tpl.ID))
		} else {
			seenTemplates[tpl.ID] = struct{}{}
		}
		if strings.TrimSpace(tpl.Name) == "" {
			errs = append(errs, prefix+".name is required")
		}
		if tpl.RecurrenceDays != nil && *tpl.RecurrenceDays < 1 {
			errs = append(errs, prefix+".recurrence_days must be positive")
		}
		if tpl.PreferredAssigneeID != nil {
			if _, ok := seenPeople[*tpl.PreferredAssigneeID]; !ok {
				errs = append(errs, fmt.Sprintf("%s.preferred_assignee_id %d not found in people", prefix, *tpl.PreferredAssigneeID))
			}
		}
		validateRFC3339Field(&errs, prefix+".created_at", tpl.CreatedAt)
		validateRFC3339Field(&errs, prefix+".updated_at", tpl.UpdatedAt)
	}

	seenTasks := make(map[int64]struct{}, len(p.Tasks))
	for i, task := range p.Tasks {
		prefix := fmt.Sprintf("tasks[%d]", i)
		if task.ID <= 0 {
			errs = append(errs, prefix+".id must be positive")
		} else if _, dup := seenTasks[task.ID]; dup {
			errs = append(errs, fmt.Sprintf("%s.id duplicate id %d", prefix, task.ID))
		} else {
			seenTasks[task.ID] = struct{}{}
		}

		if task.TemplateID <= 0 {
			errs = append(errs, prefix+".template_id must be positive")
		} else if _, ok := seenTemplates[task.TemplateID]; !ok {
			errs = append(errs, fmt.Sprintf("%s.template_id %d not found in templates", prefix, task.TemplateID))
		}
		if strings.TrimSpace(task.TemplateName) == "" {
			errs = append(errs, prefix+".template_name is required")
		}
		if !isValidTaskStatus(task.Status) {
			errs = append(errs, fmt.Sprintf("%s.status %q is invalid (must be pending, done, or skipped)", prefix, task.Status))
		}
		validateRFC3339Field(&errs, prefix+".due_at", task.DueAt)
		if task.AssignedToID != nil {
			if _, ok := seenPeople[*task.AssignedToID]; !ok {
				errs = append(errs, fmt.Sprintf("%s.assigned_to_id %d not found in people", prefix, *task.AssignedToID))
			}
		}
		if task.CompletedByID != nil {
			if _, ok := seenPeople[*task.CompletedByID]; !ok {
				errs = append(errs, fmt.Sprintf("%s.completed_by_id %d not found in people", prefix, *task.CompletedByID))
			}
		}
		if task.CompletedAt != nil {
			validateRFC3339Field(&errs, prefix+".completed_at", *task.CompletedAt)
		}
		validateRFC3339Field(&errs, prefix+".created_at", task.CreatedAt)
		validateRFC3339Field(&errs, prefix+".updated_at", task.UpdatedAt)
	}

	return taskImportDryRunResponse{
		Valid:  len(errs) == 0,
		DryRun: true,
		Counts: taskImportCounts{
			People:    len(p.People),
			Templates: len(p.Templates),
			Tasks:     len(p.Tasks),
		},
		Errors: errs,
	}
}

func jsonImportDryRunHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := auth.RequireAuth(w, r); !ok {
			return
		}

		dryRunVals := r.URL.Query()["dry_run"]
		if len(dryRunVals) != 1 || dryRunVals[0] != "true" {
			writeJSONError(w, http.StatusBadRequest, "dry_run=true query parameter is required")
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxTaskImportBodyBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSONError(w, http.StatusBadRequest, "request body too large")
				return
			}
			writeJSONError(w, http.StatusBadRequest, "could not read request body")
			return
		}

		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			writeJSONError(w, http.StatusBadRequest, "invalid json: expected object")
			return
		}

		var payload taskExportPayload
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeJSONError(w, http.StatusBadRequest, "invalid json: unexpected trailing data")
			return
		}

		result := validateTaskExportPayload(payload)
		writeJSONResponse(w, http.StatusOK, result)
	})
}
