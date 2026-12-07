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

// ProviderFunc reports whether an extension with id is visible from the file
// at path, whatever kind it serves: what tells a `from "<id>"` that is not
// installed from one naming an installed package of another kind.
type ProviderFunc func(path, id string) bool

var (
	specMu       sync.RWMutex
	specFunc     SpecFunc     = builtinSpec
	providerFunc ProviderFunc = builtinProvider
)

// builtinSpec is lint's default view: only the extensions compiled into the
// binary (extension.BuiltinSpec — empty unless a test registered one).
func builtinSpec(_, kind, _ string) (extension.DeclarationSpec, bool) {
	return extension.BuiltinSpec(kind)
}

// builtinProvider is lint's default view of ids: the built-in extensions.
func builtinProvider(_, id string) bool {
	for _, ext := range extension.Builtins() {
		if ext.ID() == id {
			return true
		}
	}
	return false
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

// SetExtensionProviders replaces how lint tells whether an extension id is
// installed, alongside SetExtensionSpecs and with the same view. nil restores
// the built-in-only default.
func SetExtensionProviders(f ProviderFunc) {
	specMu.Lock()
	defer specMu.Unlock()
	if f == nil {
		f = builtinProvider
	}
	providerFunc = f
}

func extensionProvider(path, id string) bool {
	specMu.RLock()
	f := providerFunc
	specMu.RUnlock()
	return f(path, id)
}
