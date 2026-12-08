package telemetry

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// collector is a fake OTLP/HTTP receiver keeping the span names it decoded
// and the last request's headers.
type collector struct {
	mu      sync.Mutex
	names   []string
	header  http.Header
	path    string
	fail    atomic.Int32 // answer 503 to this many requests first
	retried atomic.Int32
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.fail.Add(-1) >= 0 {
		c.retried.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body = zr
	}
	raw, _ := io.ReadAll(body)
	var td tracepb.TracesData
	if err := proto.Unmarshal(raw, &td); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.header, c.path = r.Header.Clone(), r.URL.Path
	for _, rs := range td.ResourceSpans {
		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans {
				c.names = append(c.names, s.Name)
			}
		}
	}
}

func clearOTLPEnv(t *testing.T) {
	for _, v := range []string{"ENDPOINT", "HEADERS", "TIMEOUT", "COMPRESSION", "CERTIFICATE", "CLIENT_CERTIFICATE", "CLIENT_KEY", "PROTOCOL"} {
		t.Setenv("OTEL_EXPORTER_OTLP_"+v, "")
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_"+v, "")
	}
	t.Setenv("OTEL_SDK_DISABLED", "")
	t.Setenv("OTEL_TRACES_EXPORTER", "")
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
}

// Init with an endpoint exports the spans a run makes to <endpoint>/v1/traces,
// as protobuf, with the configured headers and compression, and retries a
// collector that asks it to.
func TestInitExportsOverOTLPHTTP(t *testing.T) {
	clearOTLPEnv(t)
	col := &collector{}
	col.fail.Store(1)
	srv := httptest.NewServer(col)
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL+"/")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-tenant=acme,authorization=Bearer%20tok")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_COMPRESSION", "gzip")

	var errs strings.Builder
	shutdown, err := Init(context.Background(), "v9", &errs)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	_, span := Start(context.Background(), "mhl.run W")
	End(span, nil)
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v (errors: %s)", err, errs.String())
	}

	col.mu.Lock()
	defer col.mu.Unlock()
	if len(col.names) != 1 || col.names[0] != "mhl.run W" {
		t.Fatalf("collector got spans %v, want [mhl.run W] (errors: %s)", col.names, errs.String())
	}
	if col.path != "/v1/traces" {
		t.Errorf("path = %q, want /v1/traces", col.path)
	}
	if col.header.Get("X-Tenant") != "acme" || col.header.Get("Authorization") != "Bearer tok" {
		t.Errorf("headers = %v", col.header)
	}
	if col.header.Get("Content-Type") != "application/x-protobuf" || !strings.HasPrefix(col.header.Get("User-Agent"), "mhl/v9 ") {
		t.Errorf("content type / user agent = %q / %q", col.header.Get("Content-Type"), col.header.Get("User-Agent"))
	}
	if col.retried.Load() != 1 {
		t.Errorf("503s answered = %d, want 1 retried", col.retried.Load())
	}
}

func TestOTLPClientConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := newOTLPClient(env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "http://general:4318",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces:4318/custom",
		"OTEL_EXPORTER_OTLP_TIMEOUT":         "2500",
	}), "v")
	if err != nil {
		t.Fatal(err)
	}
	if c.url != "https://traces:4318/custom" {
		t.Errorf("url = %q, want the traces endpoint as given", c.url)
	}
	if c.timeout.Milliseconds() != 2500 {
		t.Errorf("timeout = %v", c.timeout)
	}

	for name, vars := range map[string]map[string]string{
		"not a url":        {"OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4318"},
		"bad header":       {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_HEADERS": "novalue"},
		"bad timeout":      {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_TIMEOUT": "10s"},
		"bad compression":  {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_COMPRESSION": "zstd"},
		"missing ca":       {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_CERTIFICATE": "/nonexistent/ca.pem"},
		"cert without key": {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE": "/x.pem"},
	} {
		if _, err := newOTLPClient(env(vars), "v"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}

	// A malformed header never echoes its value, usually a credential.
	_, err = newOTLPClient(env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://c", "OTEL_EXPORTER_OTLP_HEADERS": "authorization=%zzsecret"}), "v")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v, want one that does not quote the value", err)
	}
}

// A collector that refuses for good is not retried.
func TestOTLPClientPermanentFailure(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	c, err := newOTLPClient(func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT" {
			return srv.URL + "/v1/traces"
		}
		return ""
	}, "v")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.UploadTraces(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("err = %v, want the 400", err)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
}

// A collector that is not there fails the export at once rather than
// holding a run's exit for the whole timeout.
func TestOTLPClientRefusedIsFinal(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens there now
	c, err := newOTLPClient(func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
			return url
		}
		return ""
	}, "v")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := c.UploadTraces(context.Background(), nil); err == nil {
		t.Fatal("upload to a closed port succeeded")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("gave up after %v, want at once", d)
	}
}
