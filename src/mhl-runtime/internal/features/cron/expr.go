// Package cron is what `mhl cron` schedules with: five-field cron
// expressions (Parse, Schedule.Next, Schedule.Describe), the job registry
// under ~/.mhl/cron (Registry), the decision of which jobs a tick fires
// (Decide), the run files a fired job leaves behind, the locks that keep two
// ticks — or two runs of one job — apart, and the one entry the operating
// system runs every minute (Backend: the user's crontab, or a launchd agent).
//
// It knows nothing about `.mh`: a job names a file, a workflow and raw
// `key=value` inputs; internal/cli validates and runs them.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed five-field cron expression: minute, hour, day of
// month, month, day of week. Occurrences are wall-clock times in the
// location of the time Next is given.
type Schedule struct {
	src                           string
	minute, hour, dom, month, dow bits
	// domStar / dowStar: the field starts with `*` (`*/2` included). As in
	// Vixie cron and cronie, a day matches on day-of-month OR day-of-week
	// only when neither field starts with `*`; otherwise both must match.
	domStar, dowStar bool
}

// bits is a set of small integers (0..63).
type bits uint64

func (b bits) has(n int) bool { return b&(1<<uint(n)) != 0 }

// count returns how many values are in the set.
func (b bits) count() int {
	n := 0
	for ; b != 0; b &= b - 1 {
		n++
	}
	return n
}

// values lists the set's members in [lo, hi], ascending.
func (b bits) values(lo, hi int) []int {
	var out []int
	for n := lo; n <= hi; n++ {
		if b.has(n) {
			out = append(out, n)
		}
	}
	return out
}

type field struct {
	name   string
	lo, hi int
	names  []string // names[i] is the value lo+i (months, weekdays)
}

var (
	fMinute = field{name: "minute", lo: 0, hi: 59}
	fHour   = field{name: "hour", lo: 0, hi: 23}
	fDom    = field{name: "day-of-month", lo: 1, hi: 31}
	fMonth  = field{name: "month", lo: 1, hi: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}}
	// 7 is Sunday too; folded into 0 after parsing.
	fDow = field{name: "day-of-week", lo: 0, hi: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}
)

// macros are the `@name` shorthands. @reboot has no place in a schedule
// the tick evaluates every minute, so it is refused with its own message.
var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// Parse reads a five-field cron expression: each field `*`, a value, a
// range `a-b`, a step `*/n` or `a-b/n`, or a comma list of those; months
// and weekdays also by name (`jan`, `mon-fri`); 0 and 7 are both Sunday.
// `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly` and
// `@annually` stand for their usual expansions.
func Parse(expr string) (*Schedule, error) {
	src := strings.TrimSpace(expr)
	body := src
	if strings.HasPrefix(body, "@") {
		if strings.EqualFold(body, "@reboot") {
			return nil, fmt.Errorf("cron expression %q: @reboot is not supported (mhl cron runs a job on a schedule, not at boot)", expr)
		}
		m, ok := macros[strings.ToLower(body)]
		if !ok {
			return nil, fmt.Errorf("cron expression %q: unknown shorthand (one of @hourly, @daily, @midnight, @weekly, @monthly, @yearly, @annually)", expr)
		}
		body = m
	}
	parts := strings.Fields(body)
	if len(parts) != 5 {
		return nil, fmt.Errorf("cron expression %q: want 5 fields (minute hour day-of-month month day-of-week), got %d", expr, len(parts))
	}
	s := &Schedule{src: src}
	var err error
	if s.minute, err = parseField(parts[0], fMinute); err != nil {
		return nil, fmt.Errorf("cron expression %q: %w", expr, err)
	}
	if s.hour, err = parseField(parts[1], fHour); err != nil {
		return nil, fmt.Errorf("cron expression %q: %w", expr, err)
	}
	if s.dom, err = parseField(parts[2], fDom); err != nil {
		return nil, fmt.Errorf("cron expression %q: %w", expr, err)
	}
	if s.month, err = parseField(parts[3], fMonth); err != nil {
		return nil, fmt.Errorf("cron expression %q: %w", expr, err)
	}
	if s.dow, err = parseField(parts[4], fDow); err != nil {
		return nil, fmt.Errorf("cron expression %q: %w", expr, err)
	}
	if s.dow.has(7) {
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar = strings.HasPrefix(parts[2], "*")
	s.dowStar = strings.HasPrefix(parts[4], "*")
	return s, nil
}

func parseField(text string, f field) (bits, error) {
	var set bits
	for _, item := range strings.Split(text, ",") {
		if item == "" {
			return 0, fmt.Errorf("%s field %q: empty list item", f.name, text)
		}
		rng, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%s field %q: step %q is not a positive number", f.name, text, stepText)
			}
			step = n
		}
		lo, hi := f.lo, f.hi
		switch {
		case rng == "*":
			if f.name == fDow.name {
				hi = 6 // `*` is every day once; 7 would only repeat Sunday
			}
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = fieldValue(a, f); err != nil {
				return 0, fmt.Errorf("%s field %q: %w", f.name, text, err)
			}
			if hi, err = fieldValue(b, f); err != nil {
				return 0, fmt.Errorf("%s field %q: %w", f.name, text, err)
			}
			if lo > hi {
				return 0, fmt.Errorf("%s field %q: range %q runs backwards", f.name, text, rng)
			}
		default:
			if hasStep {
				return 0, fmt.Errorf("%s field %q: a step needs a range or *, like %d-%d/%s", f.name, text, f.lo, f.hi, stepText)
			}
			v, err := fieldValue(rng, f)
			if err != nil {
				return 0, fmt.Errorf("%s field %q: %w", f.name, text, err)
			}
			lo, hi = v, v
		}
		for v := lo; v <= hi; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, nil
}

func fieldValue(text string, f field) (int, error) {
	for i, name := range f.names {
		if strings.EqualFold(text, name) {
			return f.lo + i, nil
		}
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", text)
	}
	if n < f.lo || n > f.hi {
		return 0, fmt.Errorf("%d is out of range %d-%d", n, f.lo, f.hi)
	}
	return n, nil
}

// String returns the expression as it was given.
func (s *Schedule) String() string { return s.src }

// EveryMinute reports whether the minute field takes every minute — the
// mistake behind `* * * 5 *`, which reads like "at 5" but fires every
// minute of May.
func (s *Schedule) EveryMinute() bool { return s.minute.count() == 60 }

func (s *Schedule) dayMatches(t time.Time) bool {
	dom := s.dom.has(t.Day())
	dow := s.dow.has(int(t.Weekday()))
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}

// searchYears bounds Next: a 29 February can be 8 years away (2096 → 2104).
const searchYears = 9

// Next returns the first occurrence strictly after after, in after's
// location, and false when there is none within nine years (`0 0 30 2 *`).
//
// Occurrences are wall-clock minutes. One that a daylight-saving jump skips
// fires at the first instant after the jump; one a fall-back repeats fires
// once, on its first pass — the same as cronie for fixed-time jobs.
func (s *Schedule) Next(after time.Time) (time.Time, bool) {
	loc := after.Location()
	w := wallOf(after)
	for {
		var ok bool
		if w, ok = s.nextWall(w); !ok {
			return time.Time{}, false
		}
		if t := instantOf(w, loc); t.After(after) {
			return t, true
		}
	}
}

// nextWall returns the first matching wall-clock minute after w. Wall
// times are carried as UTC values so the calendar arithmetic never meets a
// zone transition.
func (s *Schedule) nextWall(w time.Time) (time.Time, bool) {
	limit := w.AddDate(searchYears, 0, 0)
	t := w.Add(time.Minute)
	for t.Before(limit) {
		switch {
		case !s.month.has(int(t.Month())):
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !s.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !s.hour.has(t.Hour()):
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
		case !s.minute.has(t.Minute()):
			t = t.Add(time.Minute)
		default:
			return t, true
		}
	}
	return time.Time{}, false
}

// wallOf is t's wall-clock minute, as a UTC value.
func wallOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

// instantOf maps the wall-clock minute w to the instant it fires at in loc:
// the end of the gap when a spring-forward skips w, and the earlier of the
// two instants when a fall-back repeats it.
func instantOf(w time.Time, loc *time.Location) time.Time {
	r := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, loc)
	if got := wallOf(r); !got.Equal(w) {
		// w does not exist: r is w read in the offset before or after the
		// gap. The gap's edge is the boundary of r's zone period.
		start, end := r.ZoneBounds()
		if got.Before(w) && !end.IsZero() {
			return end
		}
		if !start.IsZero() {
			return start
		}
		return r
	}
	// w may exist twice: when the zone period r is in began by turning the
	// clock back, the same wall time also happened in the period before.
	start, _ := r.ZoneBounds()
	if start.IsZero() {
		return r
	}
	_, offPrev := start.Add(-time.Second).Zone()
	_, offR := r.Zone()
	if offPrev > offR {
		earlier := r.Add(-time.Duration(offPrev-offR) * time.Second)
		if wallOf(earlier.In(loc)).Equal(w) {
			return earlier
		}
	}
	return r
}
