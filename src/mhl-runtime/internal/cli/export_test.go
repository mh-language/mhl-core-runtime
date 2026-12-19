package cli

import (
	"io"
	"sort"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/cron"
)

// SetOfficialList swaps the official package list `mhl extension install
// <id>` reads (internal/extension/official) for list, so a test in cli_test
// can point an id at a local server. It returns the restore.
func SetOfficialList(list map[string]string) func() {
	prevSource, prevIDs := officialSource, officialIDs
	officialSource = func(id string) (string, bool) {
		s, ok := list[id]
		return s, ok
	}
	officialIDs = func() []string {
		ids := make([]string, 0, len(list))
		for id := range list {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids
	}
	return func() { officialSource, officialIDs = prevSource, prevIDs }
}

// SetCron swaps `mhl cron`'s scheduler backend and clock for a test, and
// makes a tick run each due job in-process, synchronously, instead of
// spawning a detached `mhl cron run`. It returns the restore.
func SetCron(b cron.Backend, now func() time.Time) func() {
	prevBackend, prevNow, prevSpawn := cronBackend, cronNow, cronSpawn
	cronBackend = func() (cron.Backend, error) { return b, nil }
	cronNow = now
	cronSpawn = func(_ *cron.Registry, id string, scheduled time.Time) error {
		_ = runCron([]string{"run", id, "--scheduled", scheduled.Format(time.RFC3339)}, io.Discard)
		return nil
	}
	return func() { cronBackend, cronNow, cronSpawn = prevBackend, prevNow, prevSpawn }
}

// StartTelemetry is startTelemetry, for the tests in cli_test.
var StartTelemetry = startTelemetry
