package interpreter

import (
	"fmt"
	"io"
	"net/http"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// sessionExtensions, when set, contributes the external extensions the CLI
// discovered for this invocation (from .mhl/extensions.lock). It is a hook so
// the engine never imports internal/extension/external — the CLI owns the
// process lifecycle and closes them at the end of the run. nil = builtins
// only (tests, the LSP).
var sessionExtensions func(uses []extension.Use) []extension.Extension

// SetSessionExtensions installs the provider. The CLI calls it once at the
// start of `mhl run`/`mhl test` and clears it (nil) at the end. f is given
// what a program declares, so it checks the integrity of those extensions
// only, and returns every usable one; it must be safe for concurrent use.
func SetSessionExtensions(f func(uses []extension.Use) []extension.Extension) { sessionExtensions = f }

// CheckSessionExtensions has the session provider check the extensions prog
// declares, ahead of its first step: a refused one is reported before
// anything runs, not at the first call to it. prog's imports must already be
// resolved.
func CheckSessionExtensions(prog *ast.Program) {
	if sessionExtensions != nil {
		sessionExtensions(extensionUses(prog))
	}
}

// extensionUses lists the extensions prog declares, imports included.
func extensionUses(prog *ast.Program) []extension.Use {
	if prog == nil {
		return nil
	}
	var uses []extension.Use
	for _, d := range prog.Decls {
		if e := d.Extension; e != nil {
			uses = append(uses, extension.Use{Kind: e.Kind, Provider: e.Provider})
		}
	}
	return uses
}

// newExtensionRegistry builds the Registry for one mhl execution: a fresh
// in-process host (shared HTTP transport, auth-backed secret resolution,
// redacted logging to out) seeded with every built-in extension plus any
// session (external) extensions.
//
// The built-in set lives in internal/extension (extension.Builtins) so lint
// and the LSP can read its metadata without importing the engine; the runtime
// registers none itself (tests register fakes). Bloc A keeps this cheap-and-fresh per top-level evalCtx, mirroring
// aliasTypesFor; the "one Registry per execution" optimisation in the plan's
// performance section is a later change — the session extensions are the same
// *External pointers across every per-context registry, so each still owns
// exactly one process regardless of how many registries reference it.
func newExtensionRegistry(out io.Writer, prog *ast.Program) *extension.Registry {
	host := &inProcessHost{client: http.DefaultClient}
	if out != nil {
		host.log = func(line string) { fmt.Fprintln(out, line) }
	}
	reg := extension.NewRegistry(host)
	for _, ext := range extension.Builtins() {
		reg.Register(ext)
	}
	if sessionExtensions != nil {
		for _, ext := range sessionExtensions(extensionUses(prog)) {
			if err := reg.TryRegister(ext); err != nil && out != nil {
				fmt.Fprintf(out, "warning: extension %q not loaded: %v\n", ext.ID(), err)
			}
		}
	}
	return reg
}
