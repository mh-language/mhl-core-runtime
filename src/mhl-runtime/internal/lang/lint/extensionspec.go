package lint

import (
	"sync"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// SpecFunc resolves the spec of the extension serving an `extension <kind>`
// declaration written in the file at path — provider is its `from "<id>"`
// clause, "" when it has none. ok is false when no extension the caller knows
// serves kind.
type SpecFunc func(path, kind, provider string) (spec extension.DeclarationSpec, ok bool)

var (
	specMu   sync.RWMutex
	specFunc SpecFunc = builtinSpec
)

// builtinSpec is lint's default view: only the extensions compiled into the
// binary (extension.BuiltinSpec — empty unless something imported
// internal/extbuiltin).
func builtinSpec(_, kind, _ string) (extension.DeclarationSpec, bool) {
	return extension.BuiltinSpec(kind)
}

// SetExtensionSpecs replaces how lint finds an extension's spec. lint knows no
// extension itself; a composition root that also sees the project's locked and
// the bundled extensions (internal/cli, internal/lsp) installs a resolver with
// the runtime's precedence. nil restores the built-in-only default.
func SetExtensionSpecs(f SpecFunc) {
	specMu.Lock()
	defer specMu.Unlock()
	if f == nil {
		f = builtinSpec
	}
	specFunc = f
}

func extensionSpec(path, kind, provider string) (extension.DeclarationSpec, bool) {
	specMu.RLock()
	f := specFunc
	specMu.RUnlock()
	return f(path, kind, provider)
}
