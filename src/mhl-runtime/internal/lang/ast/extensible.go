package ast

import "github.com/alecthomas/participle/v2/lexer"

// Extensible is a single-file, author-time declaration of an mhl external
// extension: `extensible <kind> { ... }` carries both the extension.json
// manifest (id, api_version, executable, permissions, ...) and the
// capability's declaration (properties/methods) that would otherwise live
// in a separate JSON manifest plus a declarations sidecar. Kind is a bare
// identifier, not a quoted string — the same shape an `extension <kind>
// <Name>` usage site already writes it in, e.g. `extension mcp GitHub`; a
// declaration keeps the two consistent rather than introducing a `kind
// "..."` clause of its own. It is read by internal/extension/external's
// manifest loader — never by the interpreter — so its Items give back plain
// data (a manifest object literal, a properties block, bare method
// signatures), not runtime behavior. A leading `/** ... **/` block comment
// and trailing `///...` line comments carry documentation; neither is part
// of this grammar (mhl has no block-comment syntax, and `///...` already
// lexes as an ordinary elided line comment — the third `/` is just more
// comment text to the lexer) — internal/extension/external recovers both
// with its own scan of the source text, keyed off each node's Pos.
//
//	/**
//	TTL-first key/value cache backed by Redis.
//	**/
//	extensible cache {
//	    manifest: {
//	        id: "dev.mhl.cache-redis",
//	        api_version: "1",
//	        executable: "bin/mhl-cache-redis"
//	    }
//	    properties: {
//	        url: string /// redis://[user:pass@]host:port/db
//	    }
//	    get(key: string): any /// The JSON-decoded value, or null.
//	}
type Extensible struct {
	Pos   lexer.Position
	Kind  string            `parser:"'extensible' @Ident '{'"`
	Items []*ExtensibleItem `parser:"@@* '}'"`
}

// ExtensibleItem is one entry of an Extensible body: the manifest object
// literal, a properties block, or one bare method signature. Exactly one
// field is non-nil.
type ExtensibleItem struct {
	Pos        lexer.Position
	Manifest   *Expr                 `parser:"( 'manifest' ':' @@"`
	Properties []*ExtensibleProperty `parser:"| 'properties' ':' '{' @@* '}'"`
	Method     *ExtensibleMethod     `parser:"| @@ )"`
}

// ExtensibleProperty is one `name: Type` entry of a properties block — a
// config field the extension's declaration accepts, with no default or
// value, just its shape — optionally followed by the host-enforced rules
// extension.PropertySpec carries:
//
//	protocol: string in ["auto", "2026-07-28"]          // Values
//	password: string sensitive                          // Sensitive
//	headers: object sensitive ["Authorization"]         // SensitiveKeys
type ExtensibleProperty struct {
	Pos       lexer.Position
	Name      string               `parser:"@Ident ':'"`
	Type      *TypeExpr            `parser:"@@"`
	Values    *ExtensibleValues    `parser:"@@?" digest:"omitzero"`
	Sensitive *ExtensibleSensitive `parser:"@@?" digest:"omitzero"`
}

// ExtensibleValues is an ExtensibleProperty's `in ["a", "b"]` clause: the
// closed set of strings the property accepts (extension.PropertySpec.Values).
type ExtensibleValues struct {
	Pos   lexer.Position
	Items []string `parser:"'in' '[' ( @String ( ',' @String )* ','? )? ']'"`
}

// ExtensibleSensitive is an ExtensibleProperty's `sensitive` clause: bare, the
// whole value is a credential; with a list, only the values under those keys
// of an object-valued property are. It comes after an `in [...]` clause, and
// the negative lookahead keeps a next property that is itself named
// `sensitive` (`sensitive: string`) a property, not this clause.
type ExtensibleSensitive struct {
	Pos     lexer.Position
	Keyword bool     `parser:"@'sensitive' (?! ':' )"`
	Keys    []string `parser:"( '[' ( @String ( ',' @String )* ','? )? ']' )?"`
}

// ExtensibleMethod is one bare `name(params): ReturnType` signature — an
// operation the bound capability exposes. It has no body: Extensible only
// declares the surface, an external process implements it. The return type
// follows `:`, exactly like a tool method's. The older `-> ReturnType` form
// still parses (LegacyArrow) so an already-installed extension keeps
// loading, but mhl lint rejects it — `->` means "produces this body", never
// "returns this type".
type ExtensibleMethod struct {
	Pos         lexer.Position
	Name        string    `parser:"@Ident '('"`
	Params      []*Param  `parser:"( @@ ( ',' @@ )* )? ')'"`
	LegacyArrow bool      `parser:"( ':' | @'->' )" digest:"omitzero"`
	Returns     *TypeExpr `parser:"@@"`
}
