package official

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// about.json says what each listed package is, in a sentence, and which
// declaration kinds it serves — what a tool shows someone choosing a package
// before it is installed (an installed one describes itself: its manifest).
// It is written by hand, beside extensions.json, which `make official-list`
// rewrites: a package added to the list takes an entry here too
// (TestAboutCoversTheList).
//
//go:embed about.json
var rawAbout []byte

// Info is what the list says of one package besides its archive.
type Info struct {
	Kinds   []string `json:"kinds"`
	Summary string   `json:"summary"`
}

var about = func() map[string]Info {
	var m map[string]Info
	if err := json.Unmarshal(rawAbout, &m); err != nil {
		panic(fmt.Sprintf("internal/extension/official/about.json: %v", err))
	}
	return m
}()

// About returns the description of official package id, and whether there
// is one.
func About(id string) (Info, bool) {
	info, ok := about[id]
	return info, ok
}
