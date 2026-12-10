package cron

import (
	"strings"
	"testing"
	"time"
)

func mustParse(t *testing.T, expr string) *Schedule {
	t.Helper()
	s, err := Parse(expr)
	if err != nil {
		t.Fatalf("Parse(%q): %v", expr, err)
	}
	return s
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"* * * *":        "want 5 fields",
		"* * * * * *":    "want 5 fields",
		"60 * * * *":     "out of range",
		"* 24 * * *":     "out of range",
		"* * 0 * *":      "out of range",
		"* * * 13 *":     "out of range",
		"* * * * 8":      "out of range",
		"5-1 * * * *":    "runs backwards",
		"*/0 * * * *":    "positive number",
		"5/10 * * * *":   "a step needs a range or *",
		"1,,2 * * * *":   "empty list item",
		"x * * * *":      "not a number",
		"@reboot":        "@reboot is not supported",
		"@fortnightly":   "unknown shorthand",
		"* * * smarch *": "not a number",
	}
	for expr, want := range cases {
		_, err := Parse(expr)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want an error containing %q", expr, err, want)
		}
	}
}

func TestNext(t *testing.T) {
	utc := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		expr, after string
		want        []string
	}{
		{"0 5 * * *", "2026-12-10 04:59", []string{"2026-12-10 05:00", "2026-12-11 05:00"}},
		{"0 5 * * *", "2026-12-10 05:00", []string{"2026-12-11 05:00"}},
		{"*/5 * * * *", "2026-12-10 14:31", []string{"2026-12-10 14:35", "2026-12-10 14:40"}},
		{"* * * 5 *", "2026-12-10 05:00", []string{"2027-05-01 00:00", "2027-05-01 00:01", "2027-05-01 00:02"}},
		{"0 9 * * mon-fri", "2026-12-11 10:00", []string{"2026-12-14 09:00"}}, // Friday → Monday
		{"0 0 29 2 *", "2026-01-01 00:00", []string{"2028-02-29 00:00", "2032-02-29 00:00"}},
		{"0 0 1 1 *", "2026-12-31 23:59", []string{"2027-01-01 00:00"}},
		{"@hourly", "2026-12-10 14:00", []string{"2026-12-10 15:00"}},
		{"0 12 * * 7", "2026-12-10 00:00", []string{"2026-12-13 12:00"}}, // 7 is Sunday
		// Both day fields restricted: day 1 OR Monday.
		{"0 0 1 * 1", "2026-12-01 00:00", []string{"2026-12-07 00:00", "2026-12-14 00:00", "2026-12-21 00:00", "2026-12-28 00:00", "2027-01-01 00:00"}},
		// A day field starting with * makes it AND: odd days that are Mondays.
		{"0 0 */2 * 1", "2026-12-01 00:00", []string{"2026-12-07 00:00", "2026-12-21 00:00", "2027-01-11 00:00"}},
		{"30 8-17/3 * * *", "2026-12-10 09:00", []string{"2026-12-10 11:30", "2026-12-10 14:30", "2026-12-10 17:30", "2026-12-11 08:30"}},
	}
	for _, tc := range cases {
		s := mustParse(t, tc.expr)
		at := utc(tc.after)
		for _, w := range tc.want {
			got, ok := s.Next(at)
			if !ok || !got.Equal(utc(w)) {
				t.Errorf("%q after %s: got %s %v, want %s", tc.expr, at.Format("2006-01-02 15:04"), got.Format("2006-01-02 15:04"), ok, w)
				break
			}
			at = got
		}
	}
}

func TestNextNever(t *testing.T) {
	for _, expr := range []string{"0 0 30 2 *", "0 0 31 4 *"} {
		if got, ok := mustParse(t, expr).Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
			t.Errorf("%q: got %s, want no occurrence", expr, got)
		}
	}
}

// TestNextDaylightSaving pins the two transitions in New York: 2026-03-08
// skips 02:00-02:59, 2026-11-01 repeats 01:00-01:59.
func TestNextDaylightSaving(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	at := func(y int, m time.Month, d, h, mi int) time.Time { return time.Date(y, m, d, h, mi, 0, 0, ny) }

	// Skipped: 02:30 fires once, when the clock jumps to 03:00 EDT.
	s := mustParse(t, "30 2 * * *")
	got, _ := s.Next(at(2026, 3, 7, 12, 0))
	if !got.Equal(at(2026, 3, 8, 3, 0)) {
		t.Errorf("spring forward: got %s, want 2026-03-08 03:00 EDT", got)
	}
	if next, _ := s.Next(got); !next.Equal(at(2026, 3, 9, 2, 30)) {
		t.Errorf("after the gap: got %s, want 2026-03-09 02:30", next)
	}
	// Every minute of the gap collapses into that one instant.
	s = mustParse(t, "*/15 2 * * *")
	got, _ = s.Next(at(2026, 3, 8, 1, 59))
	if !got.Equal(at(2026, 3, 8, 3, 0)) {
		t.Errorf("gap, every 15 min: got %s, want 03:00 EDT", got)
	}
	if next, _ := s.Next(got); !next.Equal(at(2026, 3, 9, 2, 0)) {
		t.Errorf("gap, every 15 min, then: got %s, want 2026-03-09 02:00", next)
	}

	// Repeated: 01:30 fires once, on the first (EDT) pass.
	s = mustParse(t, "30 1 * * *")
	first, _ := s.Next(at(2026, 10, 31, 12, 0))
	if _, off := first.Zone(); off != -4*3600 || first.Hour() != 1 || first.Minute() != 30 {
		t.Errorf("fall back: got %s, want 01:30 EDT", first)
	}
	if next, _ := s.Next(first); !next.Equal(at(2026, 11, 2, 1, 30)) {
		t.Errorf("fall back, no second 01:30: got %s, want 2026-11-02 01:30", next)
	}
	// From inside the second pass, the next one is the following day.
	secondPass := first.Add(time.Hour + 10*time.Minute) // 01:40 EST
	if next, _ := s.Next(secondPass); !next.Equal(at(2026, 11, 2, 1, 30)) {
		t.Errorf("from the second pass: got %s, want 2026-11-02 01:30", next)
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]string{
		"0 5 * * *":         "at 05:00, every day",
		"* * * 5 *":         "every minute, in May",
		"* * * * *":         "every minute",
		"*/5 * * * *":       "every 5 minutes",
		"@hourly":           "every hour, on the hour",
		"15 * * * *":        "at minute 15 of every hour",
		"0 9 * * 1-5":       "at 09:00, on Monday through Friday",
		"0 9,13,18 * * *":   "at 09:00, 13:00 and 18:00, every day",
		"0 0 1 * *":         "at 00:00, on day 1 of the month",
		"0 0 29 2 *":        "at 00:00, on day 29 of the month, in February",
		"30 8 1,15 * 1":     "at 08:30, on day 1 and 15 of the month or on Monday",
		"*/10 9-17 * * 1-5": "every 10 minutes during hours 9-17, on Monday through Friday",
		"* 9 * * *":         "every minute during hour 9, every day",
		"0 0 1 1,7 *":       "at 00:00, on day 1 of the month, in January and July",
	}
	for expr, want := range cases {
		if got := mustParse(t, expr).Describe(); got != want {
			t.Errorf("Describe(%q) = %q, want %q", expr, got, want)
		}
	}
}

func TestEveryMinute(t *testing.T) {
	for expr, want := range map[string]bool{"* * * 5 *": true, "0-59 5 * * *": true, "0 5 * * *": false, "*/5 * * * *": false} {
		if got := mustParse(t, expr).EveryMinute(); got != want {
			t.Errorf("EveryMinute(%q) = %v, want %v", expr, got, want)
		}
	}
}
