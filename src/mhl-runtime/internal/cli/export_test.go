package cli

import "sort"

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
