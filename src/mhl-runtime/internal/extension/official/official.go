// Package official is the list of the official extension packages this
// runtime release vouches for: every package of one packages-v* release, each
// id with its archive, pinned by `#sha256=`. `mhl extension install <id>`
// installs from it, so a project opts into a package without pasting its URL.
// Nothing is installed or shipped otherwise: the runtime has no MCP or A2A
// client of its own, so a project that declares `extension mcp` / `extension
// a2a` installs `mhl.mcp` / `mhl.a2a` once, and one that declares `extension
// state S from "mhl.state.redis"` installs that package.
//
// The list is extensions.json beside this file, embedded at build time, and
// rewritten by `make official-list TAG=packages-vX.Y.Z`. Its format is the pin
// `mhl extension bundle` reads (which ignores "kinds"); `make
// official-extensions` bundles the packages the test suite runs from it.
// "kinds" names, for a declaration kind exactly one official package serves,
// that package: what a declaration without `from` is told to install. A kind
// several packages serve (`state`, `data`) has no entry; its declarations name
// the package with `from`, and the hint comes from that id.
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

// InstallHint is the sentence that tells a project how to get the
// declaration `extension <kind> <Name> [from "<provider>"]` served: with a
// provider, that id when the list has it; without one, the official package
// for kind. It is "" when the list has no such package.
func InstallHint(kind, provider string) string {
	id, ok := provider, false
	if provider != "" {
		_, ok = Source(provider)
	} else {
		id, ok = ForKind(kind)
	}
	if !ok {
		return ""
	}
	return fmt.Sprintf("install the official package with `mhl extension install %s`", id)
}
