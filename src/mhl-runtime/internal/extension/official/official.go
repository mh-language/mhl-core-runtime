// Package official is the list of the official extension packages this
// runtime release vouches for: each id with the archive of a packages-v*
// release, pinned by `#sha256=`. `mhl extension install <id>` installs from
// it, so a project opts into a package without pasting its URL. Nothing is
// installed or shipped otherwise: the runtime has no MCP or A2A client of
// its own, so a project that declares `extension mcp` / `extension a2a`
// installs `mhl.mcp` / `mhl.a2a` once.
//
// The list is extensions.json beside this file, embedded at build time. Its
// format is the pin `mhl extension bundle` reads (which ignores "kinds"), so
// `make official-extensions` builds the same packages for the test suite.
// "kinds" names, for a declaration kind, the official package that serves it:
// what the "no extension serves kind" error and lint's warning suggest.
package official

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
)

//go:embed extensions.json
var raw []byte

var sources, kinds = mustParse(raw)

func mustParse(b []byte) (map[string]string, map[string]string) {
	var l struct {
		Extensions map[string]string `json:"extensions"`
		Kinds      map[string]string `json:"kinds"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		panic(fmt.Sprintf("internal/extension/official/extensions.json: %v", err))
	}
	if l.Extensions == nil {
		l.Extensions = map[string]string{}
	}
	if l.Kinds == nil {
		l.Kinds = map[string]string{}
	}
	return l.Extensions, l.Kinds
}

// Source returns the pinned archive (URL#sha256=hex) of the official package
// id, and whether this runtime lists one.
func Source(id string) (string, bool) {
	s, ok := sources[id]
	return s, ok
}

// IDs lists the official package ids, sorted.
func IDs() []string {
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ForKind returns the official package id that serves the declaration kind
// (`extension mcp X` → "mhl.mcp"), and whether the list names one.
func ForKind(kind string) (string, bool) {
	id, ok := kinds[kind]
	return id, ok
}

// Kinds lists the declaration kinds an official package serves, sorted.
func Kinds() []string {
	ks := make([]string, 0, len(kinds))
	for k := range kinds {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// InstallHint is the sentence that tells a project how to get the kind
// served, or "" when no official package serves it.
func InstallHint(kind string) string {
	id, ok := ForKind(kind)
	if !ok {
		return ""
	}
	return fmt.Sprintf("install the official package with `mhl extension install %s`", id)
}
