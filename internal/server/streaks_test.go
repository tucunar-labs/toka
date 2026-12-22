package server

import (
	"testing"
	"time"
)

func TestUTCDayNumberBoundariesAndTimezones(t *testing.T) {
	// 2026-12-21T23:59:59Z and 2026-12-22T00:00:01Z are 2 seconds apart across UTC midnight -> consecutive days.
	beforeMidnight := time.Date(2026, 12, 21, 23, 59, 59, 0, time.UTC)
	afterMidnight := time.Date(2026, 12, 22, 0, 0, 1, 0, time.UTC)
	if got := utcDayNumber(afterMidnight) - utcDayNumber(beforeMidnight); got != 1 {
		t.Fatalf("across UTC midnight: diff = %d, want 1", got)
	}

	// Non-UTC offset: 2026-12-22T01:30:00+02:00 == 2026-12-21T23:30:00Z (same UTC day as beforeMidnight).
	plusTwo := time.FixedZone("UTC+2", 2*3600)
	sameUTCDay := time.Date(2026, 12, 22, 1, 30, 0, 0, plusTwo)
	if utcDayNumber(sameUTCDay) != utcDayNumber(beforeMidnight) {
		t.Fatalf("UTC+2 timestamp should map to same UTC day as 2026-12-21T23:59:59Z")
	}

	// Non-UTC negative offset: 2026-12-21T20:00:00-05:00 == 2026-12-22T01:00:00Z (same UTC day as afterMidnight).
	minusFive := time.FixedZone("UTC-5", -5*3600)
	nextUTCDay := time.Date(2026, 12, 21, 20, 0, 0, 0, minusFive)
	if utcDayNumber(nextUTCDay) != utcDayNumber(afterMidnight) {
		t.Fatalf("UTC-5 timestamp should map to same UTC day as 2026-12-22T00:00:01Z")
	}

	// Leap day transition: 2024-02-28 -> 2024-02-29 -> 2024-03-01.
	d1 := utcDayNumber(time.Date(2024, 2, 28, 23, 0, 0, 0, time.UTC))
	d2 := utcDayNumber(time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC))
	d3 := utcDayNumber(time.Date(2024, 3, 1, 1, 0, 0, 0, time.UTC))
	if d2-d1 != 1 || d3-d2 != 1 {
		t.Fatalf("leap day sequence not consecutive: %d, %d, %d", d1, d2, d3)
	}

	// Year boundary: 2026-12-31 -> 2027-01-01.
	y1 := utcDayNumber(time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC))
	y2 := utcDayNumber(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if y2-y1 != 1 {
		t.Fatalf("year boundary not consecutive: %d, %d", y1, y2)
	}
}

func TestComputeStreaks(t *testing.T) {
	today := utcDayNumber(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))

	tests := []struct {
		name        string
		dayOffsets  []int64
		wantCurrent int
		wantLongest int
	}{
		{
			name:        "empty",
			dayOffsets:  nil,
			wantCurrent: 0,
			wantLongest: 0,
		},
		{
			name:        "only today",
			dayOffsets:  []int64{0},
			wantCurrent: 1,
			wantLongest: 1,
		},
		{
			name:        "only yesterday keeps streak alive",
			dayOffsets:  []int64{-1},
			wantCurrent: 1,
			wantLongest: 1,
		},
		{
			name:        "two days ago breaks current streak",
			dayOffsets:  []int64{-2},
			wantCurrent: 0,
			wantLongest: 1,
		},
		{
			name:        "consecutive run ending today",
			dayOffsets:  []int64{-3, -2, -1, 0},
			wantCurrent: 4,
			wantLongest: 4,
		},
		{
			name:        "consecutive run ending yesterday",
			dayOffsets:  []int64{-4, -3, -2, -1},
			wantCurrent: 4,
			wantLongest: 4,
		},
		{
			name:        "gap with older longer streak",
			dayOffsets:  []int64{-10, -9, -8, -7, -6, -3, -2, -1, 0},
			wantCurrent: 4,
			wantLongest: 5,
		},
		{
			name:        "gap before today resets current to 1",
			dayOffsets:  []int64{-5, -4, -3, -2, 0},
			wantCurrent: 1,
			wantLongest: 4,
		},
		{
			name:        "duplicates and unsorted input",
			dayOffsets:  []int64{0, -2, -1, -2, 0, -1, -5, -5},
			wantCurrent: 3,
			wantLongest: 3,
		},
		{
			name:        "multiple gaps all expired",
			dayOffsets:  []int64{-12, -11, -10, -7, -6, -3},
			wantCurrent: 0,
			wantLongest: 3,
		},
		{
			name:        "future day ignored for current streak",
			dayOffsets:  []int64{-1, 0, 1},
			wantCurrent: 2,
			wantLongest: 3,
		},
		{
			name:        "only future day gives zero current",
			dayOffsets:  []int64{1},
			wantCurrent: 0,
			wantLongest: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			days := make([]int64, len(tc.dayOffsets))
			for i, off := range tc.dayOffsets {
				days[i] = today + off
			}
			gotCur, gotLong := computeStreaks(days, today)
			if gotCur != tc.wantCurrent || gotLong != tc.wantLongest {
				t.Fatalf("computeStreaks(%v) = (current=%d, longest=%d), want (%d, %d)",
					tc.dayOffsets, gotCur, gotLong, tc.wantCurrent, tc.wantLongest)
			}
		})
	}
}
