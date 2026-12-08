package main

import (
	"encoding/hex"
	"testing"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

const (
	tTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	tSpan  = "00f067aa0ba902b7"
	tChild = "1111111111111111"
)

func TestSpanToOTLP(t *testing.T) {
	rs, skipped := toOTLP([]span{
		{TraceID: tTrace, SpanID: tSpan, Name: "mhl.run W", Start: 100, End: 200, Status: "ok",
			Attributes: map[string]any{"mhl.workflow": "W", "mhl.resumed": false, "mhl.loop.iterations": float64(3), "ratio": 0.5}},
		{TraceID: tTrace, SpanID: tChild, ParentSpanID: tSpan, TraceState: "k=v", Name: "mhl.step S", Start: 120, End: 180,
			Status: "error", Error: "boom"},
		{TraceID: "nothex", SpanID: tSpan, Name: "bad"},
		{TraceID: tTrace, SpanID: "0000000000000000", Name: "zero"},
	}, resource(func(string) string { return "" }, "v3.4.0"), "v3.4.0")
	if skipped != 2 {
		t.Errorf("skipped = %d, want 2", skipped)
	}
	if len(rs) != 1 || len(rs[0].ScopeSpans) != 1 {
		t.Fatalf("resource spans = %v", rs)
	}
	scope := rs[0].ScopeSpans[0]
	if scope.Scope.Name != "mhl" || scope.Scope.Version != "v3.4.0" || len(scope.Spans) != 2 {
		t.Fatalf("scope = %v", scope)
	}
	run, step := scope.Spans[0], scope.Spans[1]
	if hex.EncodeToString(run.TraceId) != tTrace || hex.EncodeToString(run.SpanId) != tSpan || run.ParentSpanId != nil {
		t.Errorf("run ids = %x %x %x", run.TraceId, run.SpanId, run.ParentSpanId)
	}
	if run.StartTimeUnixNano != 100 || run.EndTimeUnixNano != 200 || run.Status != nil {
		t.Errorf("run = %v", run)
	}
	got := map[string]any{}
	for _, kv := range run.Attributes {
		switch v := kv.Value.Value.(type) {
		case *commonpb.AnyValue_StringValue:
			got[kv.Key] = v.StringValue
		case *commonpb.AnyValue_BoolValue:
			got[kv.Key] = v.BoolValue
		case *commonpb.AnyValue_IntValue:
			got[kv.Key] = v.IntValue
		case *commonpb.AnyValue_DoubleValue:
			got[kv.Key] = v.DoubleValue
		}
	}
	for key, want := range map[string]any{"mhl.workflow": "W", "mhl.resumed": false, "mhl.loop.iterations": int64(3), "ratio": 0.5} {
		if got[key] != want {
			t.Errorf("attribute %s = %#v, want %#v", key, got[key], want)
		}
	}
	if hex.EncodeToString(step.ParentSpanId) != tSpan || step.TraceState != "k=v" {
		t.Errorf("step parent/state = %x %q", step.ParentSpanId, step.TraceState)
	}
	if step.Status.GetCode() != tracepb.Status_STATUS_CODE_ERROR || step.Status.GetMessage() != "boom" {
		t.Errorf("step status = %v", step.Status)
	}
	if len(step.Events) != 1 || step.Events[0].Name != "exception" || step.Events[0].Attributes[0].Value.GetStringValue() != "boom" {
		t.Errorf("step events = %v", step.Events)
	}
}

func TestResource(t *testing.T) {
	env := map[string]string{
		"OTEL_RESOURCE_ATTRIBUTES": "service.name=from-attrs,deployment.environment=prod,team=a%20b,broken",
		"OTEL_SERVICE_NAME":        "from-name",
	}
	res := resource(func(k string) string { return env[k] }, "v3.4.0")
	got := map[string]string{}
	for _, kv := range res.Attributes {
		got[kv.Key] = kv.Value.GetStringValue()
	}
	want := map[string]string{"service.name": "from-name", "service.version": "v3.4.0", "deployment.environment": "prod", "team": "a b"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if res := resource(func(string) string { return "" }, ""); res.Attributes[0].Value.GetStringValue() != "mhl" {
		t.Errorf("default service.name = %v", res.Attributes[0])
	}
}
