package types

import "sort"

// JSONSchema renders t as a JSON Schema fragment (the dialect MCP tool
// `inputSchema` and A2A skill schemas use — plain `{"type": ...}`, no
// `$schema` header). It mirrors Type.String(): a projection of the same
// vocabulary into a different surface.
//
//   - Any        → {}                       (an empty schema accepts anything)
//   - string     → {"type": "string"}
//   - path       → {"type": "string", "format": "path"}   (not a standard
//     format: a client that does not know it ignores it)
//   - url        → {"type": "string", "format": "uri"}
//   - datetime   → {"type": "string", "format": "date-time"}
//   - date       → {"type": "string", "format": "date"}
//   - number     → {"type": "number"}
//   - int        → {"type": "integer"}
//   - bool       → {"type": "boolean"}
//   - T[]        → {"type": "array", "items": <schema(T)>}   (items omitted when Elem is nil)
//   - {a: T, …}  → {"type": "object", "properties": {a: <schema(T)>, …},
//     "required": [<every non-optional field>],
//     "additionalProperties": true}
//     Every non-optional field is required and extra fields are allowed, matching
//     Check's structural (not exact) object rule.
//   - enum X     → {"type": "string", "description": "mhl enum X"}
//     Best-effort: a Type of Kind EnumKind carries no variant list (see the
//     Type doc), so the concrete `"enum": [...]` list — when wanted — is the
//     caller's to add from the `enum` declaration.
func (t Type) JSONSchema() map[string]any {
	switch t.Kind {
	case StringKind:
		switch t.Format {
		case FormatPath:
			return map[string]any{"type": "string", "format": "path"}
		case FormatURL:
			return map[string]any{"type": "string", "format": "uri"}
		case FormatDatetime:
			return map[string]any{"type": "string", "format": "date-time"}
		case FormatDate:
			return map[string]any{"type": "string", "format": "date"}
		}
		return map[string]any{"type": "string"}
	case NumberKind:
		if t.Format == FormatInt {
			return map[string]any{"type": "integer"}
		}
		return map[string]any{"type": "number"}
	case BoolKind:
		return map[string]any{"type": "boolean"}
	case EnumKind:
		return map[string]any{"type": "string", "description": "mhl enum " + t.Name}
	case ArrayKind:
		s := map[string]any{"type": "array"}
		if t.Elem != nil {
			s["items"] = t.Elem.JSONSchema()
		}
		return s
	case ObjectKind:
		if t.Fields == nil {
			return map[string]any{"type": "object", "additionalProperties": true}
		}
		props := make(map[string]any, len(t.Fields))
		required := make([]string, 0, len(t.Fields))
		for name, ft := range t.Fields {
			props[name] = ft.JSONSchema()
			if !t.IsOptional(name) {
				required = append(required, name)
			}
		}
		sort.Strings(required)
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             required,
			"additionalProperties": true,
		}
	default: // AnyKind
		return map[string]any{}
	}
}
