package official

import (
	"sort"
	"testing"
)

// Every listed package is described, and nothing else is: the description
// is what a package manager shows before the package is installed.
func TestAboutCoversTheList(t *testing.T) {
	for _, id := range IDs() {
		info, ok := About(id)
		if !ok {
			t.Errorf("about.json has no entry for %s", id)
			continue
		}
		if len(info.Kinds) == 0 || info.Summary == "" {
			t.Errorf("%s: about.json needs its kinds and a summary, got %+v", id, info)
		}
	}
	var extra []string
	for id := range about {
		if _, ok := Source(id); !ok {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		t.Errorf("about.json describes packages the list does not have: %v", extra)
	}
}

// The kinds map of extensions.json and about.json agree on which package
// serves a kind.
func TestAboutAgreesWithTheKindsMap(t *testing.T) {
	for _, kind := range Kinds() {
		id, _ := ForKind(kind)
		info, _ := About(id)
		found := false
		for _, k := range info.Kinds {
			found = found || k == kind
		}
		if !found {
			t.Errorf("extensions.json says %s serves %q; about.json lists %v", id, kind, info.Kinds)
		}
	}
}
