package telemetry

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
)

// W3C Trace Context (https://www.w3.org/TR/trace-context/): the one format
// trace context crosses a process boundary in, as the traceparent and
// tracestate HTTP headers or the TRACEPARENT and TRACESTATE environment
// variables (the names the OpenTelemetry specification gives the latter).

// maxTraceState bounds a tracestate value carried along (the W3C limit is 32
// members; 512 characters is the length a vendor must at least propagate).
const maxTraceState = 512

// parseTraceparent reads a traceparent value. It accepts a future version's
// longer value by its version-00 prefix, as the specification asks.
func parseTraceparent(v string) (SpanContext, bool) {
	v = strings.TrimSpace(v)
	if len(v) < 55 || v[2] != '-' || v[35] != '-' || v[52] != '-' {
		return SpanContext{}, false
	}
	version := v[:2]
	if version == "ff" || !isLowerHex(version) || (version == "00" && len(v) != 55) || (len(v) > 55 && v[55] != '-') {
		return SpanContext{}, false
	}
	var sc SpanContext
	if !isLowerHex(v[3:35]) || !isLowerHex(v[36:52]) || !isLowerHex(v[53:55]) {
		return SpanContext{}, false
	}
	_, _ = hex.Decode(sc.TraceID[:], []byte(v[3:35]))
	_, _ = hex.Decode(sc.SpanID[:], []byte(v[36:52]))
	var flags [1]byte
	_, _ = hex.Decode(flags[:], []byte(v[53:55]))
	sc.Sampled = flags[0]&1 == 1
	return sc, sc.IsValid()
}

// formatTraceparent writes sc as a version-00 traceparent value.
func formatTraceparent(sc SpanContext) string {
	flags := "00"
	if sc.Sampled {
		flags = "01"
	}
	return "00-" + hexString(sc.TraceID[:]) + "-" + hexString(sc.SpanID[:]) + "-" + flags
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func hexString(b []byte) string { return hex.EncodeToString(b) }

// extract returns ctx carrying the trace context in parent and state, or ctx
// itself when parent is absent or invalid.
func extract(ctx context.Context, parent, state string) context.Context {
	sc, ok := parseTraceparent(parent)
	if !ok {
		return ctx
	}
	if state = strings.TrimSpace(state); len(state) <= maxTraceState {
		sc.State = state
	}
	return withRemote(ctx, sc)
}

// ExtractHTTP returns ctx carrying the trace context of h's traceparent and
// tracestate headers, or ctx itself when h has none (or an invalid one).
func ExtractHTTP(ctx context.Context, h http.Header) context.Context {
	if len(h.Values("Traceparent")) != 1 {
		return ctx // none, or ambiguous
	}
	return extract(ctx, h.Get("Traceparent"), strings.Join(h.Values("Tracestate"), ","))
}

// ExtractEnv returns ctx carrying the trace context of the TRACEPARENT and
// TRACESTATE variables getenv reads, or ctx itself when there is none.
func ExtractEnv(ctx context.Context, getenv func(string) string) context.Context {
	return extract(ctx, getenv("TRACEPARENT"), getenv("TRACESTATE"))
}

// InjectEnv returns the TRACEPARENT (and TRACESTATE, when there is one) a
// child process should see so its spans join the trace in ctx, or nil when
// ctx carries no valid trace context.
func InjectEnv(ctx context.Context) map[string]string {
	sc := fromContext(ctx).sc
	if !sc.IsValid() {
		return nil
	}
	out := map[string]string{"TRACEPARENT": formatTraceparent(sc)}
	if sc.State != "" {
		out["TRACESTATE"] = sc.State
	}
	return out
}
