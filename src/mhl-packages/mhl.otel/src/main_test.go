package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// session drives serve as the runtime does: initialize, then each call, then
// shutdown. It returns the response to each call, in order.
func session(t *testing.T, calls ...map[string]any) []rpc {
	t.Helper()
	var in strings.Builder
	write := func(id int, method string, params any) {
		b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		in.Write(append(b, '\n'))
	}
	write(1, "initialize", map[string]any{"api_version": "1", "host": "mhl", "host_version": "v3.4.0"})
	for i, c := range calls {
		write(i+2, "call", c)
	}
	write(0, "shutdown", nil)

	pr, pw := io.Pipe()
	done := make(chan struct{})
	var out []rpc
	go func() {
		defer close(done)
		dec := json.NewDecoder(pr)
		for {
			var m rpc
			if dec.Decode(&m) != nil {
				return
			}
			out = append(out, m)
		}
	}()
	serve(strings.NewReader(in.String()), pw, newExporter(os.Getenv))
	pw.Close()
	<-done
	if len(out) != len(calls)+1 {
		t.Fatalf("responses = %v, want initialize + %d", out, len(calls))
	}
	var hs map[string]any
	b, _ := json.Marshal(out[0].Result)
	_ = json.Unmarshal(b, &hs)
	if hs["api_version"] != "1" {
		t.Errorf("initialize = %v", hs)
	}
	return out[1:]
}

func exportCall(spans ...span) map[string]any {
	return map[string]any{"declaration": map[string]any{"kind": "telemetry", "name": "telemetry"}, "operation": "export",
		"named_args": map[string]any{"spans": spans}}
}

var sample = span{TraceID: tTrace, SpanID: tSpan, Name: "mhl.run W", Start: 1, End: 2, Status: "ok",
	Attributes: map[string]any{"mhl.workflow": "W"}}

// received is what a fake collector decoded.
type received struct {
	mu       sync.Mutex
	names    []string
	services []string
	headers  http.Header
}

func (r *received) add(req *coltracepb.ExportTraceServiceRequest, h http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headers = h
	for _, rs := range req.ResourceSpans {
		for _, kv := range rs.Resource.Attributes {
			if kv.Key == "service.name" {
				r.services = append(r.services, kv.Value.GetStringValue())
			}
		}
		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans {
				r.names = append(r.names, s.Name)
			}
		}
	}
}

func clearEnv(t *testing.T) {
	for _, k := range []string{"OTEL_SDK_DISABLED", "OTEL_TRACES_EXPORTER", "OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES"} {
		t.Setenv(k, "")
	}
	for _, k := range []string{"ENDPOINT", "PROTOCOL", "HEADERS", "TIMEOUT", "COMPRESSION", "INSECURE", "CERTIFICATE"} {
		t.Setenv("OTEL_EXPORTER_OTLP_"+k, "")
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_"+k, "")
	}
}

func TestExportOverHTTP(t *testing.T) {
	clearEnv(t)
	got := &received{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req coltracepb.ExportTraceServiceRequest
		if r.URL.Path != "/v1/traces" || proto.Unmarshal(body, &req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		got.add(&req, r.Header.Clone())
		w.Header().Set("Content-Type", "application/x-protobuf")
		b, _ := proto.Marshal(&coltracepb.ExportTraceServiceResponse{})
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-tenant=acme")
	t.Setenv("OTEL_SERVICE_NAME", "svc-http")

	res := session(t, exportCall(sample))
	if res[0].Error != nil {
		t.Fatalf("export: %v", res[0].Error)
	}
	if len(got.names) != 1 || got.names[0] != "mhl.run W" || got.services[0] != "svc-http" || got.headers.Get("X-Tenant") != "acme" {
		t.Errorf("collector got names=%v services=%v headers=%v", got.names, got.services, got.headers)
	}
}

type grpcCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	got *received
}

func (g *grpcCollector) Export(_ context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	g.got.add(req, nil)
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func TestExportOverGRPC(t *testing.T) {
	clearEnv(t)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := &received{}
	gs := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(gs, &grpcCollector{got: got})
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://"+lis.Addr().String())

	res := session(t, exportCall(sample))
	if res[0].Error != nil {
		t.Fatalf("export: %v", res[0].Error)
	}
	if len(got.names) != 1 || got.names[0] != "mhl.run W" {
		t.Errorf("collector got %v", got.names)
	}
}

func TestExportDisabledAndErrors(t *testing.T) {
	clearEnv(t)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)

	t.Setenv("OTEL_SDK_DISABLED", "true")
	if res := session(t, exportCall(sample)); res[0].Error != nil || hits != 0 {
		t.Errorf("disabled: error=%v hits=%d", res[0].Error, hits)
	}
	t.Setenv("OTEL_SDK_DISABLED", "")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	if res := session(t, exportCall(sample)); res[0].Error == nil || !strings.Contains(res[0].Error.Message, `"http/json"`) {
		t.Errorf("http/json: %v", res[0].Error)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	bad := map[string]any{"operation": "nope"}
	if res := session(t, bad); res[0].Error == nil || !strings.Contains(res[0].Error.Message, "unknown operation") {
		t.Errorf("unknown op: %v", res[0].Error)
	}
	missing := map[string]any{"operation": "export"}
	if res := session(t, missing); res[0].Error == nil {
		t.Error("export without spans succeeded")
	}
}
