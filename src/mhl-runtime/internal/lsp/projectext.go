package lsp

import (
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
)

// The LSP resolves extension metadata through internal/extension/external's
// file-relative view (specs.go there), which applies the runtime's precedence
// — the project's lock, then the extensions bundled with the runtime, then
// the built-ins — without starting a process or checking a hash (those are
// run-time trust concerns, external.Discover's job).

// findProjectRoot is the project (the nearest ancestor with a
// .mhl/extensions.lock) a buffer at filePath belongs to.
func findProjectRoot(filePath string) (string, bool) { return external.ProjectRoot(filePath) }

// projectExtensionSpec resolves kind for a declaration in filePath, provider
// being its `from "<id>"` (or ""). ok is false when nothing serves kind or it
// is ambiguous — the same rule the runtime's Registry.Lookup applies.
func projectExtensionSpec(filePath, kind, provider string) (extension.DeclarationSpec, bool) {
	return external.SpecFor(filePath, kind, provider)
}

// providerInfo is one extension able to serve a kind — a candidate for an
// `extension <kind> <Name> from "<id>"` clause.
type providerInfo = external.Provider

// projectProviders lists, sorted by id, every extension visible from filePath
// (locked, bundled or built-in) that serves kind.
func projectProviders(filePath, kind string) []providerInfo {
	return external.Providers(filePath, kind)
}
