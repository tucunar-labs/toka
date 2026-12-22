package auth

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewToken(t *testing.T) {
	t1 := NewToken()
	t2 := NewToken()
	if t1 == t2 {
		t.Fatal("expected distinct tokens")
	}
	raw, err := base64.RawURLEncoding.DecodeString(t1)
	if err != nil {
		t.Fatalf("token is not valid RawURLEncoding base64: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("decoded token length = %d bytes, want 32", len(raw))
	}
}

func TestNewInviteCode(t *testing.T) {
	seen := make(map[string]bool, 64)
	for range 64 {
		code := NewInviteCode()
		if len(code) != 10 {
			t.Fatalf("invite code %q length = %d, want 10", code, len(code))
		}
		for _, r := range code {
			if !strings.ContainsRune(inviteAlphabet, r) {
				t.Fatalf("invite code %q contains disallowed char %q", code, r)
			}
		}
		if seen[code] {
			t.Fatalf("duplicate invite code generated: %q", code)
		}
		seen[code] = true
	}
}

func TestHashTokenAndEqualToken(t *testing.T) {
	h1 := HashToken("secret-token")
	h2 := HashToken("secret-token")
	h3 := HashToken("other-token")

	if h1 != h2 {
		t.Fatal("HashToken must be deterministic")
	}
	if h1 == h3 {
		t.Fatal("distinct tokens must produce distinct hashes")
	}
	if _, err := hex.DecodeString(h1); err != nil || len(h1) != 64 {
		t.Fatalf("expected 64-char hex sha256 digest, got %q (err=%v)", h1, err)
	}

	if !EqualToken(h1, h2) {
		t.Fatal("EqualToken should return true for identical strings")
	}
	if EqualToken(h1, h3) {
		t.Fatal("EqualToken should return false for different strings")
	}
	if EqualToken("abc", "abcd") {
		t.Fatal("EqualToken should return false for different lengths")
	}
}

func TestContextHelpersAndRequireAuth(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	if _, _, ok := RequireAuth(rec, req); ok {
		t.Fatal("expected RequireAuth to fail on empty context")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	wantPerson := Person{ID: 7, HouseholdID: 3, Name: "Ana"}
	// Missing household ID still fails.
	ctxOnlyPerson := context.WithValue(req.Context(), PersonKey, wantPerson)
	rec = httptest.NewRecorder()
	if _, _, ok := RequireAuth(rec, req.WithContext(ctxOnlyPerson)); ok {
		t.Fatal("expected RequireAuth to fail without household id")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	ctx := context.WithValue(ctxOnlyPerson, HouseholdKey, wantPerson.HouseholdID)
	rec = httptest.NewRecorder()
	gotPerson, gotHID, ok := RequireAuth(rec, req.WithContext(ctx))
	if !ok {
		t.Fatal("expected RequireAuth to succeed")
	}
	if gotPerson != wantPerson || gotHID != wantPerson.HouseholdID {
		t.Fatalf("got (%+v, %d), want (%+v, %d)", gotPerson, gotHID, wantPerson, wantPerson.HouseholdID)
	}
}
