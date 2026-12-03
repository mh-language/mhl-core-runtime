package interpreter

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// This file evaluates the agent limit fields that ast.AgentRetryConfig /
// AgentCacheConfig / AgentLimiterConfig hand back as expressions instead of
// literals — `retry: { max_attempts: env("RETRIES", "3") }` — so a limit can
// come from configuration. A literal keeps exactly the meaning it always
// had; a computed value is checked strictly, since it comes from somewhere a
// typo or an empty variable would otherwise quietly turn a limit off.

// agentCountProp evaluates a count-valued agent limit field (field names it
// in errors, e.g. "retry.max_attempts") to a positive integer.
func agentCountProp(ctx *evalCtx, agentName, field string, expr *ast.Expr, depth int) (int, error) {
	if ctx == nil {
		return 0, fmt.Errorf("agent %q: %s must be a number literal (e.g. 3)", agentName, field)
	}
	v, err := evalExprAt(ctx, expr, depth)
	if err != nil {
		return 0, fmt.Errorf("agent %q: %s: %w", agentName, field, err)
	}
	n, err := countFromValue(v)
	if err != nil {
		return 0, fmt.Errorf("agent %q: %s %w", agentName, field, err)
	}
	return n, nil
}

// countFromValue converts an evaluated value to a positive integer: a
// number, or a string holding one ("3" — what env(...) returns).
func countFromValue(v any) (int, error) {
	var n float64
	switch t := v.(type) {
	case float64:
		n = t
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, fmt.Errorf("must be a positive integer, got %q", t)
		}
		n = f
	default:
		return 0, fmt.Errorf("must be a positive integer, got %s", typeName(v))
	}
	if n < 1 || n != math.Trunc(n) || n > math.MaxInt32 {
		return 0, fmt.Errorf("must be a positive integer, got %s", strconv.FormatFloat(n, 'f', -1, 64))
	}
	return int(n), nil
}

// agentComputedDuration evaluates a duration-valued agent limit field
// handed back as an expression (agentDurationProp: a duration, a duration
// string or a number of seconds). allowZero is whether 0 is meaningful —
// a retry delay of 0 is, a cache TTL of 0 is not.
func agentComputedDuration(ctx *evalCtx, agentName, field string, expr *ast.Expr, depth int, allowZero bool) (time.Duration, error) {
	d, err := agentDurationProp(ctx, agentName, field, expr, depth)
	if err != nil {
		return 0, err
	}
	if d < 0 || (d == 0 && !allowZero) {
		want := "a positive duration"
		if allowZero {
			want = "a non-negative duration"
		}
		return 0, fmt.Errorf("agent %q: %s must be %s, got %s", agentName, field, want, d)
	}
	return d, nil
}
