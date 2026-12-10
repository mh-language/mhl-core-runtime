package cron

import (
	"fmt"
	"strconv"
	"strings"
)

var (
	monthNames = []string{"", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	dayNames   = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
)

// Describe renders the schedule in plain English — "at 05:00, every day",
// "every 5 minutes", "every minute, in May" — so `mhl cron add` can show
// what an expression means before anything is scheduled. The next
// occurrences, not this text, are the proof: it is a reading aid.
func (s *Schedule) Describe() string {
	parts := []string{s.describeTime()}
	if d := s.describeDays(); d != "" {
		parts = append(parts, d)
	}
	if s.month.count() < 12 {
		parts = append(parts, "in "+joinList(s.month.values(1, 12), func(m int) string { return monthNames[m] }, false))
	}
	return strings.Join(parts, ", ")
}

func (s *Schedule) describeTime() string {
	minutes := s.minute.values(0, 59)
	hours := s.hour.values(0, 23)
	allHours := len(hours) == 24
	switch {
	case len(minutes) == 60 && allHours:
		return "every minute"
	case len(minutes) == 60:
		return "every minute during " + hourList(hours)
	case allHours && evenStep(minutes, 60) > 1:
		return fmt.Sprintf("every %d minutes", evenStep(minutes, 60))
	case allHours && len(minutes) == 1 && minutes[0] == 0:
		return "every hour, on the hour"
	case allHours:
		return "at minute " + joinList(minutes, strconv.Itoa, true) + " of every hour"
	case len(hours) == 1 && len(minutes) == 1:
		return "at " + clock(hours[0], minutes[0])
	case len(minutes) == 1 && len(hours) <= 4:
		return "at " + joinList(hours, func(h int) string { return clock(h, minutes[0]) }, false)
	case len(minutes) == 1:
		return fmt.Sprintf("at minute %d of %s", minutes[0], hourList(hours))
	case evenStep(minutes, 60) > 1:
		return fmt.Sprintf("every %d minutes during %s", evenStep(minutes, 60), hourList(hours))
	default:
		return "at minute " + joinList(minutes, strconv.Itoa, true) + " of " + hourList(hours)
	}
}

func (s *Schedule) describeDays() string {
	doms := s.dom.values(1, 31)
	dows := s.dow.values(0, 6)
	allDom, allDow := len(doms) == 31, len(dows) == 7
	onDom := "on day " + joinList(doms, strconv.Itoa, true) + " of the month"
	onDow := "on " + joinList(dows, func(d int) string { return dayNames[d] }, true)
	switch {
	case allDom && allDow:
		if s.month.count() == 12 && s.hour.count() < 24 {
			return "every day"
		}
		return ""
	case allDow:
		return onDom
	case allDom:
		return onDow
	case s.domStar || s.dowStar:
		return onDom + " that falls " + onDow
	default:
		return onDom + " or " + onDow
	}
}

// evenStep returns n when vals is exactly 0, n, 2n, … below size, else 0.
func evenStep(vals []int, size int) int {
	if len(vals) < 2 || vals[0] != 0 {
		return 0
	}
	n := vals[1]
	if size%n != 0 || len(vals) != size/n {
		return 0
	}
	for i, v := range vals {
		if v != i*n {
			return 0
		}
	}
	return n
}

func clock(h, m int) string { return fmt.Sprintf("%02d:%02d", h, m) }

func hourList(hours []int) string {
	if len(hours) == 1 {
		return "hour " + strconv.Itoa(hours[0])
	}
	return "hours " + joinList(hours, strconv.Itoa, true)
}

// joinList renders vals as "a, b and c", collapsing runs of three or more
// consecutive values into "a-c" (or "A through C" for names) when ranges
// is set.
func joinList(vals []int, name func(int) string, ranges bool) string {
	var items []string
	for i := 0; i < len(vals); {
		j := i
		for ranges && j+1 < len(vals) && vals[j+1] == vals[j]+1 {
			j++
		}
		switch {
		case j-i >= 2:
			sep := "-"
			if _, err := strconv.Atoi(name(vals[i])); err != nil {
				sep = " through "
			}
			items = append(items, name(vals[i])+sep+name(vals[j]))
		case j > i:
			items = append(items, name(vals[i]), name(vals[j]))
		default:
			items = append(items, name(vals[i]))
		}
		i = j + 1
	}
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
