package main

import (
	"encoding/hex"
	"fmt"
	"math"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// span is one record of the runtime's export call (telemetry.SpanData in
// mhl-core-runtime).
type span struct {
	TraceID      string         `json:"trace_id"`
	SpanID       string         `json:"span_id"`
	ParentSpanID string         `json:"parent_span_id"`
	TraceState   string         `json:"trace_state"`
	Name         string         `json:"name"`
	Start        int64          `json:"start_unix_nano"`
	End          int64          `json:"end_unix_nano"`
	Attributes   map[string]any `json:"attributes"`
	Status       string         `json:"status"`
	Error        string         `json:"error"`
}

// scopeName is the instrumentation scope mhl spans are reported under.
const scopeName = "mhl"

// toOTLP translates spans into one OTLP ResourceSpans for res. A record whose
// ids do not parse is skipped and counted in skipped: one bad record must not
// lose the batch.
func toOTLP(spans []span, res *resourcepb.Resource, hostVersion string) (out []*tracepb.ResourceSpans, skipped int) {
	pb := make([]*tracepb.Span, 0, len(spans))
	for _, s := range spans {
		p, err := spanToOTLP(s)
		if err != nil {
			skipped++
			continue
		}
		pb = append(pb, p)
	}
	if len(pb) == 0 {
		return nil, skipped
	}
	return []*tracepb.ResourceSpans{{
		Resource: res,
		ScopeSpans: []*tracepb.ScopeSpans{{
			Scope: &commonpb.InstrumentationScope{Name: scopeName, Version: hostVersion},
			Spans: pb,
		}},
	}}, skipped
}

func spanToOTLP(s span) (*tracepb.Span, error) {
	traceID, err := decodeID(s.TraceID, 16)
	if err != nil {
		return nil, fmt.Errorf("trace_id: %w", err)
	}
	spanID, err := decodeID(s.SpanID, 8)
	if err != nil {
		return nil, fmt.Errorf("span_id: %w", err)
	}
	var parent []byte
	if s.ParentSpanID != "" {
		if parent, err = decodeID(s.ParentSpanID, 8); err != nil {
			return nil, fmt.Errorf("parent_span_id: %w", err)
		}
	}
	p := &tracepb.Span{
		TraceId:           traceID,
		SpanId:            spanID,
		ParentSpanId:      parent,
		TraceState:        s.TraceState,
		Name:              s.Name,
		Kind:              tracepb.Span_SPAN_KIND_INTERNAL,
		StartTimeUnixNano: uint64(max(s.Start, 0)),
		EndTimeUnixNano:   uint64(max(s.End, 0)),
		Attributes:        attributes(s.Attributes),
	}
	if s.Status == "error" {
		p.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: s.Error}
		// The OpenTelemetry convention for a failure's detail.
		p.Events = []*tracepb.Span_Event{{
			Name:         "exception",
			TimeUnixNano: p.EndTimeUnixNano,
			Attributes:   []*commonpb.KeyValue{stringKV("exception.message", s.Error)},
		}}
	}
	return p, nil
}

func decodeID(s string, n int) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != n {
		return nil, fmt.Errorf("%q is not %d hex bytes", s, n)
	}
	for _, c := range b {
		if c != 0 {
			return b, nil
		}
	}
	return nil, fmt.Errorf("%q is all zeros", s)
}

// attributes translates JSON values: strings, booleans, and numbers — an
// integral one as an int, as the runtime recorded it. Anything else is sent
// as its text.
func attributes(m map[string]any) []*commonpb.KeyValue {
	out := make([]*commonpb.KeyValue, 0, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out = append(out, stringKV(k, x))
		case bool:
			out = append(out, &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: x}}})
		case float64:
			if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
				out = append(out, &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: int64(x)}}})
			} else {
				out = append(out, &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: x}}})
			}
		case nil:
		default:
			out = append(out, stringKV(k, fmt.Sprint(x)))
		}
	}
	return out
}

func stringKV(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}
