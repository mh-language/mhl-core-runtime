package lsp

import (
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"

	_ "github.com/mh-language/mhl-core-runtime/internal/extbuiltin" // populate extension.Builtins()
)

// The diagnostics the LSP publishes (lint.Source) check an extension
// declaration against the same spec completion shows.
func init() { lint.SetExtensionSpecs(external.SpecFor) }

// This file makes the LSP's knowledge of `extension` declarations
// metadata-driven: property lists, dot-callable method names, and signature
// help all come from a DeclarationSpec / MethodSpec rather than from tables
// hand-copied out of the interpreter. Whatever serves the kind for the
// buffer's file — an extension the project locked, one bundled with the
// runtime, or a built-in (internal/extbuiltin), in that order, as at run time
// (projectext.go) — supplies it, so a custom kind (e.g. a `cache` extension
// backed by mhl-cache-redis) gets the same completion/signature-help support
// a built-in one does, and a project that pins its own `mhl.mcp` sees that
// version's surface. path "" means no file: the built-ins alone.

// extensionSpec resolves kind to the DeclarationSpec of the extension that
// serves it for a declaration in path — the one with id provider when the
// declaration names one (`from "<id>"`). ok is false when nothing serves
// kind, or it is ambiguous (the runtime rejects that too).
func extensionSpec(path, kind, provider string) (extension.DeclarationSpec, bool) {
	if path == "" {
		return extension.BuiltinSpec(kind)
	}
	return projectExtensionSpec(path, kind, provider)
}

// extensionMethodNames returns the dot-callable method names extension kind
// exposes, or nil for an unknown kind.
func extensionMethodNames(path, kind, provider string) []string {
	spec, ok := extensionSpec(path, kind, provider)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(spec.Methods))
	for _, m := range spec.Methods {
		out = append(out, m.Name)
	}
	return out
}

// extensionPropertyItems returns the property-name completions valid directly
// inside a declaration body of the given kind.
func extensionPropertyItems(path, kind, provider string) []completionItem {
	spec, ok := extensionSpec(path, kind, provider)
	if !ok {
		return nil
	}
	items := make([]completionItem, 0, len(spec.Properties))
	for _, p := range spec.Properties {
		detail := p.Documentation
		if p.Type != "" {
			detail = p.Type
			if p.Documentation != "" {
				detail += " — " + p.Documentation
			}
		}
		items = append(items, propertyItem(p.Name, detail))
	}
	return items
}

// extensionMethodSigs builds the signature-help table for an extension kind
// from its MethodSpec entries.
func extensionMethodSigs(path, kind, provider string) map[string]sig {
	spec, ok := extensionSpec(path, kind, provider)
	if !ok {
		return map[string]sig{}
	}
	out := make(map[string]sig, len(spec.Methods))
	for _, m := range spec.Methods {
		params := make([]string, 0, len(m.Params))
		var paramDocs map[string]string
		for _, p := range m.Params {
			params = append(params, p.Name)
			if p.Documentation != "" {
				if paramDocs == nil {
					paramDocs = map[string]string{}
				}
				paramDocs[p.Name] = p.Documentation
			}
		}
		label := m.Signature
		if label == "" {
			label = m.Name + "(...)"
		}
		out[m.Name] = sig{Label: label, Params: params, Doc: m.Documentation, ParamDocs: paramDocs}
	}
	return out
}
