package extension

import (
	"fmt"
	"strings"
)

// This file applies a DeclarationSpec's per-property rules (the property set
// itself, then PropertySpec's Values, Sensitive and SensitiveKeys) to a
// declaration. They are host-side rules: the Registry applies them before
// Bind whatever the extension is (built-in or external), and lint reuses the
// same wording for literals.

// ValuesMessage is the one wording for a value outside a property's Values,
// shared by lint (a literal) and the Registry (an evaluated value): e.g.
// `mcp "Wiki" protocol "1999-01-01" is not supported — use "auto" or "2026-07-28"`.
func ValuesMessage(kind, name, prop, got string, values []string) string {
	return fmt.Sprintf("%s %q %s %q is not supported — use %s", kind, name, prop, got, quotedList(values))
}

// NotStringMessage is the wording for a non-string value given to a property
// that declares Values.
func NotStringMessage(kind, name, prop string) string {
	return fmt.Sprintf("%s %q %s must be a string", kind, name, prop)
}

// quotedList renders values as `"a"`, `"a" or "b"`, `"a", "b", or "c"`.
func quotedList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	switch len(quoted) {
	case 0:
		return "nothing"
	case 1:
		return quoted[0]
	case 2:
		return quoted[0] + " or " + quoted[1]
	default:
		return strings.Join(quoted[:len(quoted)-1], ", ") + ", or " + quoted[len(quoted)-1]
	}
}

// UnknownPropertyMessage is the one wording for a property the kind's spec
// does not declare, shared by lint and the Registry (CheckDeclared): e.g.
// `a2a "Raven": unknown property "poll_timout" — the a2a extension declares
// only url, headers, timeout, poll_interval, poll_timeout`.
func UnknownPropertyMessage(kind, name, prop string, spec DeclarationSpec) string {
	if len(spec.Properties) == 0 {
		return fmt.Sprintf("%s %q: unknown property %q — the %s extension declares no properties", kind, name, prop, kind)
	}
	names := make([]string, len(spec.Properties))
	for i, p := range spec.Properties {
		names[i] = p.Name
	}
	return fmt.Sprintf("%s %q: unknown property %q — the %s extension declares only %s", kind, name, prop, kind, strings.Join(names, ", "))
}

// CheckDeclared returns an error for the first property of decl its spec
// does not declare. The extension never reads one, so a typo (`poll_timout:`)
// or a property of a newer version would otherwise be dropped in silence.
func CheckDeclared(spec DeclarationSpec, decl Declaration) error {
	for _, p := range decl.Props {
		if _, ok := spec.Property(p.Name); !ok {
			return fmt.Errorf("%s", UnknownPropertyMessage(decl.Kind, decl.Name, p.Name, spec))
		}
	}
	return nil
}

// CheckValues returns an error for the first property of decl whose spec
// declares Values and whose evaluated value is not one of them (or not a
// string). A property the spec doesn't declare, or one without Values, is not
// this function's concern.
func CheckValues(spec DeclarationSpec, decl Declaration) error {
	for _, p := range decl.Props {
		ps, ok := spec.Property(p.Name)
		if !ok || len(ps.Values) == 0 {
			continue
		}
		s, isString := p.Value.(string)
		if !isString {
			return fmt.Errorf("%s", NotStringMessage(decl.Kind, decl.Name, p.Name))
		}
		if !containsString(ps.Values, s) {
			return fmt.Errorf("%s", ValuesMessage(decl.Kind, decl.Name, p.Name, s, ps.Values))
		}
	}
	return nil
}

func containsString(values []string, s string) bool {
	for _, v := range values {
		if v == s {
			return true
		}
	}
	return false
}

// SensitiveValues collects the non-empty strings of decl that its spec marks
// as credentials: every string inside a Sensitive property (at any depth),
// and every string under a SensitiveKeys key of an object-valued property.
// The host registers them for redaction before Bind.
func SensitiveValues(spec DeclarationSpec, decl Declaration) []string {
	var out []string
	for _, p := range decl.Props {
		ps, ok := spec.Property(p.Name)
		if !ok {
			continue
		}
		if ps.Sensitive {
			out = appendStrings(out, p.Value)
			continue
		}
		if len(ps.SensitiveKeys) == 0 {
			continue
		}
		obj, isObj := p.Value.(map[string]any)
		if !isObj {
			continue
		}
		for key, v := range obj {
			for _, sk := range ps.SensitiveKeys {
				if strings.EqualFold(key, sk) {
					out = appendStrings(out, v)
					break
				}
			}
		}
	}
	return out
}

// appendStrings appends every non-empty string reachable in v.
func appendStrings(out []string, v any) []string {
	switch t := v.(type) {
	case string:
		if t != "" {
			out = append(out, t)
		}
	case []any:
		for _, item := range t {
			out = appendStrings(out, item)
		}
	case map[string]any:
		for _, item := range t {
			out = appendStrings(out, item)
		}
	}
	return out
}
