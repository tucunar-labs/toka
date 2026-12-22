package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		want       string
	}{
		{name: "remote addr ipv4", remoteAddr: "203.0.113.5:54321", want: "203.0.113.5"},
		{name: "remote addr ipv6", remoteAddr: "[2001:db8::1]:8080", want: "2001:db8::1"},
		{name: "remote addr without port", remoteAddr: "203.0.113.9", want: "203.0.113.9"},
		{name: "xff single", remoteAddr: "127.0.0.1:1234", xff: "198.51.100.7", want: "198.51.100.7"},
		{name: "xff multiple picks last", remoteAddr: "127.0.0.1:1234", xff: "1.2.3.4, 5.6.7.8, 198.51.100.9 ", want: "198.51.100.9"},
		{name: "xff empty trailing entry falls back to remote", remoteAddr: "203.0.113.4:1111", xff: "1.2.3.4,   ", want: "203.0.113.4"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := clientIP(req); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsLoopback(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"localhost", true},
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"::1", true},
		{"203.0.113.10", false},
		{"2001:db8::1", false},
		{"", false},
		{"not-an-ip", false},
	}

	for _, tc := range tests {
		if got := isLoopback(tc.ip); got != tc.want {
			t.Errorf("isLoopback(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestLimitsAllowBurstRefillAndCap(t *testing.T) {
	l := newLimits(100, 2, 1024, 4)

	// Burst of 2 succeeds, 3rd fails immediately.
	if !l.allow("203.0.113.1") || !l.allow("203.0.113.1") {
		t.Fatal("expected first two requests within burst to pass")
	}
	if l.allow("203.0.113.1") {
		t.Fatal("expected third request to be rate limited")
	}

	// Separate IP has an independent bucket.
	if !l.allow("203.0.113.2") {
		t.Fatal("expected independent bucket for second IP")
	}

	// Simulate elapsed time large enough to refill beyond burst; tokens must cap at burst.
	l.mu.Lock()
	l.buckets["203.0.113.1"].last = time.Now().Add(-time.Second)
	l.mu.Unlock()

	if !l.allow("203.0.113.1") || !l.allow("203.0.113.1") {
		t.Fatal("expected refilled bucket to allow up to burst requests")
	}
	if l.allow("203.0.113.1") {
		t.Fatal("expected bucket to be capped at burst=2")
	}
}

func TestLimitsSweepLocked(t *testing.T) {
	now := time.Now()
	l := newLimits(10, 10, 1024, 4)
	l.buckets["stale"] = &bucket{tokens: 1, last: now.Add(-11 * time.Minute)}
	l.buckets["fresh"] = &bucket{tokens: 1, last: now.Add(-5 * time.Minute)}

	// Skipped when lastSweep is recent (< 1m).
	l.lastSweep = now.Add(-30 * time.Second)
	l.sweepLocked(now)
	if _, ok := l.buckets["stale"]; !ok {
		t.Fatal("sweep should not run before 1 minute elapses")
	}

	// Runs when lastSweep >= 1m ago: evicts stale, keeps fresh.
	l.lastSweep = now.Add(-2 * time.Minute)
	l.sweepLocked(now)
	if _, ok := l.buckets["stale"]; ok {
		t.Fatal("expected stale bucket to be evicted")
	}
	if _, ok := l.buckets["fresh"]; !ok {
		t.Fatal("expected fresh bucket to be kept")
	}
}

func TestLimitsMiddleware(t *testing.T) {
	t.Run("loopback bypasses rate limit", func(t *testing.T) {
		l := newLimits(0, 0, 1024, 1)
		h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d, want 200", rec.Code)
		}
	})

	t.Run("rate limit returns 429 with Retry-After", func(t *testing.T) {
		l := newLimits(0, 1, 1024, 4)
		h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		makeReq := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "203.0.113.50:1234"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}
		if rec := makeReq(); rec.Code != http.StatusOK {
			t.Fatalf("first request: got %d, want 200", rec.Code)
		}
		rec := makeReq()
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second request: got %d, want 429", rec.Code)
		}
		if rec.Header().Get("Retry-After") != "1" {
			t.Fatalf("Retry-After = %q, want 1", rec.Header().Get("Retry-After"))
		}
	})

	t.Run("concurrency limit returns 503", func(t *testing.T) {
		l := newLimits(100, 100, 1024, 1)
		l.sem <- struct{}{} // fill semaphore
		defer func() { <-l.sem }()

		h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.51:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d, want 503", rec.Code)
		}
	})

	t.Run("maxBody wraps body with MaxBytesReader", func(t *testing.T) {
		l := newLimits(100, 100, 8, 4)
		var readErr error
		h := l.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, readErr = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("0123456789"))
		req.RemoteAddr = "203.0.113.52:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		var maxErr *http.MaxBytesError
		if !errors.As(readErr, &maxErr) {
			t.Fatalf("expected MaxBytesError, got %v", readErr)
		}
	})
}
