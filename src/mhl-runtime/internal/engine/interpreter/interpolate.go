package interpreter

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// interpolate scans s for "${...}" spans, evaluates each span's content as
// a full MHL expression against ctx (so it can reference variables, and —
// through the same evaluator — memory/agent calls), and splices the
// formatted result back into the string. A string with no "${" is returned
// unchanged, so every existing plain string literal behaves exactly as
// before; this is what lets `prompt: "Corrija: ${last_error}"` and
// `log("attempt=${attempt}")` work.
func interpolate(ctx *evalCtx, s string) (string, error) {
	return interpolateChecked(ctx, s, nil)
}

// interpolateChecked is interpolate with an optional checkSpan hook, run on
// each "${...}" span's own formatted value right before it's spliced in —
// e.g. memoryPath's path_guard: "no_traversal" (MHL-Melhorias.md #3), which
// needs to see one interpolated value in isolation (does *this* value
// contain ".."?) rather than the final concatenated string, since the
// surrounding template is author-written and may legitimately start from an
// absolute base path. nil (interpolate's own behavior) skips the check
// entirely, unchanged from before this existed.
func interpolateChecked(ctx *evalCtx, s string, checkSpan func(string) error) (string, error) {
	if !strings.Contains(s, "${") {
		return s, nil
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		start := strings.Index(s[i:], "${")
		if start == -1 {
			b.WriteString(s[i:])
			break
		}
		start += i
		b.WriteString(s[i:start])
		end, ok := matchInterpolationSpan(s, start)
		if !ok {
			return "", fmt.Errorf("unterminated \"${\" in string")
		}
		inner := s[start+2 : end]
		expr, err := parser.ParseExpr(inner)
		if err != nil {
			return "", fmt.Errorf("invalid expression in \"${%s}\": %w", inner, err)
		}
		v, err := evalExpr(ctx, expr)
		if err != nil {
			return "", fmt.Errorf("evaluating \"${%s}\": %w", inner, err)
		}
		formatted := formatValue(v)
		if checkSpan != nil {
			if err := checkSpan(formatted); err != nil {
				return "", fmt.Errorf("\"${%s}\": %w", inner, err)
			}
		}
		b.WriteString(formatted)
		i = end + 1
	}
	return b.String(), nil
}

// matchInterpolationSpan finds the "}" that closes the "${" starting at
// start. Delegates to parser.MatchInterpolationSpan, which — unlike a flat
// brace-depth count — also recurses into any double-quoted string met
// along the way, so neither a nested object literal ("${ {a: 1} }") nor a
// "}" that's really just content inside a nested string literal
// ("${ f(\"a}b\") }") closes the span in the wrong place.
func matchInterpolationSpan(s string, start int) (end int, ok bool) {
	return parser.MatchInterpolationSpan(s, start)
}

// formatValue renders an evaluated value for log(...) output and string
// interpolation: strings pass through raw, numbers drop trailing zeros,
// and structured values (array/object) render as compact JSON rather than
// Go's map[...] syntax.
func formatValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case *Closure:
		// A closure holds an AST + captured Env, not JSON-shaped data —
		// json.Marshal would either choke on it or produce noise, so it
		// gets a fixed, deliberately uninformative representation instead.
		return "<function>"
	case *spawnHandle:
		// A spawn handle is a live reference to a background call, not
		// data; its readable state is reached through `.result`/`.status`.
		return fmt.Sprintf("<task %s>", t.agentName)
	case *extensionClient:
		return t.String()
	case enumValue:
		// An enum value displays as its bare variant name — the useful
		// form for a prompt, a log line, or json.stringify. Its enum
		// identity is still distinct for `==` / `match` / type checks.
		return t.Variant
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprintf("%v", t)
		}
		return string(raw)
	}
}
