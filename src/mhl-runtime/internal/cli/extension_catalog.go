package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/extension/official"
)

// catalogVersion is bumped when the shape of `mhl extension list --format
// json` changes in a way a reader must adapt to.
const catalogVersion = 1

// catalogInstalled is one extension the project locks or the runtime
// bundles, with what its manifest declares: the kinds it serves, each with
// its properties and methods. A broken one has no declarations.
type catalogInstalled struct {
	ID           string                      `json:"id"`
	Version      string                      `json:"version"`
	Origin       string                      `json:"origin"`
	OK           bool                        `json:"ok"`
	Problem      string                      `json:"problem,omitempty"`
	Shadowed     bool                        `json:"shadowed,omitempty"`
	Declarations []extension.DeclarationSpec `json:"declarations"`
}

// catalogOfficial is one package of the runtime's official list: what
// `mhl extension install <id>` would install, and whether the project has it.
type catalogOfficial struct {
	ID        string   `json:"id"`
	Kinds     []string `json:"kinds"`
	Summary   string   `json:"summary"`
	Installed bool     `json:"installed"`
}

type catalog struct {
	Version   int                `json:"version"`
	Installed []catalogInstalled `json:"installed"`
	Official  []catalogOfficial  `json:"official"`
}

// extensionListJSON is `mhl extension list --format json`: the same
// extensions the text form lists, each with its declarations, plus the
// official list — everything an editor needs to offer a package, install it
// and write a declaration of it, without reading a manifest itself. Like the
// text form it reads no cache and starts no extension.
func extensionListJSON(out io.Writer) error {
	statuses, err := external.Inspect(".")
	if err != nil {
		return err
	}
	c := catalog{Version: catalogVersion, Installed: []catalogInstalled{}, Official: []catalogOfficial{}}
	project := map[string]bool{}
	for _, s := range statuses {
		entry := catalogInstalled{
			ID: s.ID, Version: s.Version, Origin: s.Origin.String(), OK: s.OK, Problem: s.Problem, Shadowed: s.Shadowed,
			Declarations: []extension.DeclarationSpec{},
		}
		if s.OK && s.Manifest != "" {
			if m, err := external.LoadManifest(s.Manifest); err == nil {
				entry.Declarations = append(entry.Declarations, m.Declares...)
			}
		}
		if s.Origin == extension.OriginProject {
			project[s.ID] = true
		}
		c.Installed = append(c.Installed, entry)
	}
	for _, id := range officialIDs() {
		info, _ := official.About(id)
		kinds := info.Kinds
		if kinds == nil {
			kinds = []string{}
		}
		c.Official = append(c.Official, catalogOfficial{ID: id, Kinds: kinds, Summary: info.Summary, Installed: project[id]})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(c)
}

// extensionListArgs reads `list`'s only option.
func extensionListArgs(args []string) (asJSON bool, err error) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--format" && i+1 < len(args):
			i++
			switch args[i] {
			case "json":
				asJSON = true
			case "text":
				asJSON = false
			default:
				return false, fmt.Errorf("unknown --format %q (text | json)", args[i])
			}
		default:
			return false, fmt.Errorf("usage: mhl extension list [--format text|json]")
		}
	}
	return asJSON, nil
}
