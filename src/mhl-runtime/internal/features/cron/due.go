package cron

import "time"

// Grace is how late an occurrence may be and still count as on time: the
// dispatcher runs about once a minute, so anything later was missed while
// the machine was off or asleep.
const Grace = 5 * time.Minute

// Decision is what a tick does with one job.
type Decision struct {
	// Fire: run the job for Scheduled.
	Fire bool
	// Missed: Scheduled was more than Grace late and the job's catch-up is
	// skip — record it, do not run.
	Missed bool
	// Scheduled is the latest occurrence at or before now. Every earlier
	// one not yet handled is folded into it: a job never fires twice to
	// catch up.
	Scheduled time.Time
}

// maxCatchUp bounds the walk to the latest due occurrence (a year of
// every-minute occurrences); past it the job fires for the one reached.
const maxCatchUp = 366 * 24 * 60

// Decide says whether a job whose latest handled occurrence is last fires
// at now. Occurrences are read in now's location.
func Decide(s *Schedule, last, now time.Time, catchUp string) Decision {
	next, ok := s.Next(last.In(now.Location()))
	if !ok || next.After(now) {
		return Decision{}
	}
	latest := next
	for range maxCatchUp {
		n, ok := s.Next(latest)
		if !ok || n.After(now) {
			break
		}
		latest = n
	}
	if catchUp == CatchUpSkip && now.Sub(latest) > Grace {
		return Decision{Missed: true, Scheduled: latest}
	}
	return Decision{Fire: true, Scheduled: latest}
}
