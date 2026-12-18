package main

import (
	"testing"
	"time"
)

func TestPairPreviewRange(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC) // 09:00 JST
	for _, tc := range []struct {
		name, start, end, timezone, format string
		cutoff                             time.Time
		valid                              bool
	}{
		{"one complete JST date", "2026-12-17", "2026-12-17", "Asia/Tokyo", "json", now, true},
		{"31 dates", "2026-11-17", "2026-12-17", "Asia/Tokyo", "json", now, true},
		{"32 dates", "2026-11-16", "2026-12-17", "Asia/Tokyo", "json", now, false},
		{"reverse", "2026-12-17", "2026-12-16", "Asia/Tokyo", "json", now, false},
		{"invalid JST date", "2026-12-32", "2026-12-17", "Asia/Tokyo", "json", now, false},
		{"provisional day", "2026-12-18", "2026-12-18", "Asia/Tokyo", "json", now, false},
		{"before end cutoff", "2026-12-17", "2026-12-17", "Asia/Tokyo", "json", now.Add(-10 * time.Hour), false},
		{"future cutoff", "2026-12-17", "2026-12-17", "Asia/Tokyo", "json", now.Add(time.Second), false},
		{"unsupported timezone", "2026-12-17", "2026-12-17", "UTC", "json", now, false},
		{"unsupported format", "2026-12-17", "2026-12-17", "Asia/Tokyo", "markdown", now, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to, err := validatePairPreview(tc.start, tc.end, tc.timezone, tc.format, tc.cutoff, now)
			if (err == nil) != tc.valid {
				t.Fatalf("validatePairPreview: %v", err)
			}
			if tc.valid && (from.Format(time.DateOnly) != tc.start || to.Format(time.DateOnly) != tc.end) {
				t.Fatalf("unexpected date range %s to %s", from, to)
			}
		})
	}
}
