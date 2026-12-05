package lint

import "github.com/mh-language/mhl-core-runtime/internal/lang/ast"

// checkExtensible statically validates every `extensible <kind> { ... }`
// declaration against the same structural rules
// internal/extension/external's loadExtensibleManifest enforces when it
// actually loads one — surfaced here with a file:line instead of requiring
// an `mhl extension install`/`doctor` round-trip to hit them. It does not
// duplicate the loader's semantic checks (a resolvable "manifest.id",
// api_version support, and so on) since those need the manifest object's
// values, not just its shape, and stay the loader's job alone.
func checkExtensible(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Extensible == nil {
			continue
		}
		findings = append(findings, checkOneExtensible(file, decl.Extensible)...)
	}
	return findings
}

func checkOneExtensible(file string, ext *ast.Extensible) []Finding {
	var findings []Finding

	manifestCount := 0
	seenProps := map[string]bool{}
	seenMethods := map[string]bool{}
	for _, item := range ext.Items {
		switch {
		case item.Manifest != nil:
			manifestCount++
			switch {
			case manifestCount > 1:
				findings = append(findings, Finding{
					File: fileAt(file, item.Pos), Line: item.Pos.Line, Column: item.Pos.Column,
					Message: `extensible ` + ext.Kind + `: "manifest" declared more than once`,
				})
			case ast.BareObject(item.Manifest) == nil:
				findings = append(findings, Finding{
					File: fileAt(file, item.Pos), Line: item.Pos.Line, Column: item.Pos.Column,
					Message: `extensible ` + ext.Kind + `: "manifest" must be a literal object, e.g. { id: "...", api_version: "1", executable: "..." }`,
				})
			}
		case item.Properties != nil:
			for _, p := range item.Properties {
				if seenProps[p.Name] {
					findings = append(findings, Finding{
						File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
						Message: `extensible ` + ext.Kind + `: property "` + p.Name + `" declared more than once`,
					})
				}
				seenProps[p.Name] = true
				findings = append(findings, checkExtensibleRules(file, ext.Kind, p)...)
			}
		case item.Method != nil:
			m := item.Method
			if seenMethods[m.Name] {
				findings = append(findings, Finding{
					File: fileAt(file, m.Pos), Line: m.Pos.Line, Column: m.Pos.Column,
					Message: `extensible ` + ext.Kind + `: method "` + m.Name + `" declared more than once`,
				})
			}
			seenMethods[m.Name] = true
			if m.LegacyArrow {
				findings = append(findings, Finding{
					File: fileAt(file, m.Pos), Line: m.Pos.Line, Column: m.Pos.Column,
					Message: `extensible ` + ext.Kind + `: method "` + m.Name + `" declares its return type with "->"; write it after ":" like a tool method, e.g. ` + m.Name + `(...): ` + m.Returns.String(),
				})
			}
		}
	}
	if manifestCount == 0 {
		findings = append(findings, Finding{
			File: fileAt(file, ext.Pos), Line: ext.Pos.Line, Column: ext.Pos.Column,
			Message: `extensible ` + ext.Kind + `: missing a "manifest: { ... }" block`,
		})
	}
	return findings
}

// checkExtensibleRules checks a property's `in [...]` / `sensitive [...]`
// clauses against its type: a set of allowed values only means something for
// a string, and sensitive keys only for an object (a bare `sensitive` fits
// any type: every string in the value is a credential).
func checkExtensibleRules(file, kind string, p *ast.ExtensibleProperty) []Finding {
	var findings []Finding
	typ := p.Type.String()
	if v := p.Values; v != nil {
		switch {
		case typ != "string":
			findings = append(findings, Finding{
				File: fileAt(file, v.Pos), Line: v.Pos.Line, Column: v.Pos.Column,
				Message: `extensible ` + kind + `: property "` + p.Name + `" is ` + typ + `; "in [...]" lists allowed values of a string property`,
			})
		case len(v.Items) == 0:
			findings = append(findings, Finding{
				File: fileAt(file, v.Pos), Line: v.Pos.Line, Column: v.Pos.Column,
				Message: `extensible ` + kind + `: property "` + p.Name + `" has an empty "in []"; list the values it accepts or drop the clause`,
			})
		}
	}
	if s := p.Sensitive; s != nil && len(s.Keys) > 0 && typ != "object" {
		findings = append(findings, Finding{
			File: fileAt(file, s.Pos), Line: s.Pos.Line, Column: s.Pos.Column,
			Message: `extensible ` + kind + `: property "` + p.Name + `" is ` + typ + `; "sensitive [keys]" names entries of an object property (write a bare "sensitive" to mark the whole value)`,
		})
	}
	return findings
}
