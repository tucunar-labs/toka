package handler

import (
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestNullIfEmpty(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Fatalf("nullIfEmpty(\"\") = %v, want nil", got)
	}
	if got := nullIfEmpty("hola"); got == nil || *got != "hola" {
		t.Fatalf("nullIfEmpty(\"hola\") = %v, want \"hola\"", got)
	}
}

func TestNullIfEmptyPtr(t *testing.T) {
	if got := nullIfEmptyPtr(nil); got != nil {
		t.Fatalf("nullIfEmptyPtr(nil) = %v, want nil", got)
	}
	if got := nullIfEmptyPtr(strPtr("")); got != nil {
		t.Fatalf("nullIfEmptyPtr(\"\") = %v, want nil", got)
	}
	if got := nullIfEmptyPtr(strPtr("09:00")); got == nil || *got != "09:00" {
		t.Fatalf("nullIfEmptyPtr(\"09:00\") = %v, want \"09:00\"", got)
	}
}

func TestTooLongCountsRunes(t *testing.T) {
	tests := []struct {
		name string
		s    string
		max  int
		want bool
	}{
		{"empty", "", 0, false},
		{"ascii exact", "abc", 3, false},
		{"ascii over", "abcd", 3, true},
		{"accented exact", "áéí", 3, false},
		{"accented over", "áéíó", 3, true},
		{"emoji exact", "🐣🧹🔥", 3, false},
		{"emoji over", "🐣🧹🔥✨", 3, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tooLong(tc.s, tc.max); got != tc.want {
				t.Errorf("tooLong(%q, %d) = %v, want %v", tc.s, tc.max, got, tc.want)
			}
			s := tc.s
			if got := tooLongPtr(&s, tc.max); got != tc.want {
				t.Errorf("tooLongPtr(%q, %d) = %v, want %v", tc.s, tc.max, got, tc.want)
			}
		})
	}

	if tooLongPtr(nil, 0) {
		t.Error("tooLongPtr(nil, 0) = true, want false")
	}
}

func TestValidRecurrence(t *testing.T) {
	tests := []struct {
		name string
		days *int
		want bool
	}{
		{"nil one-shot", nil, true},
		{"min valid", intPtr(1), true},
		{"typical", intPtr(7), true},
		{"max valid", intPtr(maxRecurrenceDays), true},
		{"zero invalid", intPtr(0), false},
		{"negative invalid", intPtr(-1), false},
		{"over max invalid", intPtr(maxRecurrenceDays + 1), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := validRecurrence(tc.days); got != tc.want {
				t.Errorf("validRecurrence(%v) = %v, want %v", tc.days, got, tc.want)
			}
		})
	}
}

func TestValidateTemplateFields(t *testing.T) {
	tests := []struct {
		name  string
		tName *string
		desc  *string
		days  *int
		rem   *string
		want  string
	}{
		{"all nil", nil, nil, nil, nil, ""},
		{"all valid", strPtr("Basura"), strPtr("Sacar los martes"), intPtr(7), strPtr("09:00,20:00"), ""},
		{"name too long", strPtr(strings.Repeat("a", maxNameLen+1)), nil, nil, nil, "name too long"},
		{"description too long", strPtr("ok"), strPtr(strings.Repeat("d", maxTextLen+1)), nil, nil, "description too long"},
		{"recurrence zero", strPtr("ok"), nil, intPtr(0), nil, "recurrence_days out of range"},
		{"recurrence too large", strPtr("ok"), nil, intPtr(maxRecurrenceDays + 1), nil, "recurrence_days out of range"},
		{"reminder_times too long", strPtr("ok"), nil, nil, strPtr(strings.Repeat("9", maxNameLen+1)), "reminder_times too long"},
		{"name boundary ok", strPtr(strings.Repeat("🐱", maxNameLen)), strPtr(strings.Repeat("x", maxTextLen)), intPtr(maxRecurrenceDays), strPtr(strings.Repeat("0", maxNameLen)), ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := validateTemplateFields(tc.tName, tc.desc, tc.days, tc.rem); got != tc.want {
				t.Errorf("validateTemplateFields() = %q, want %q", got, tc.want)
			}
		})
	}
}
