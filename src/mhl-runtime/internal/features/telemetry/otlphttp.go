package telemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// otlpClient sends spans to an OTLP/HTTP collector as protobuf, for the
// otlptrace exporter. It stands in for otlptracehttp, whose package links the
// collector's gRPC service stubs (and with them grpc, ~7 MB of binary) though
// it never speaks gRPC. It reads the variables otlptracehttp reads, each
// OTEL_EXPORTER_OTLP_TRACES_* one over its OTEL_EXPORTER_OTLP_* fallback:
// ENDPOINT, HEADERS, TIMEOUT, COMPRESSION, CERTIFICATE, CLIENT_CERTIFICATE
// and CLIENT_KEY.
type otlpClient struct {
	url       string
	headers   map[string]string
	timeout   time.Duration
	gzip      bool
	userAgent string
	http      *http.Client
}

// otlpTimeout is the default bound on one export, retries included.
const otlpTimeout = 10 * time.Second

// otlpEnv reads the traces-specific variable for name, else the general one.
func otlpEnv(getenv func(string) string, name string) string {
	if v := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_TRACES_" + name)); v != "" {
		return v
	}
	return strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_" + name))
}

func newOTLPClient(getenv func(string) string, version string) (*otlpClient, error) {
	c := &otlpClient{timeout: otlpTimeout, userAgent: "mhl/" + version + " OTLP-Exporter"}

	// The traces endpoint is used as given; the general one is a base URL the
	// signal's path is appended to.
	if v := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")); v != "" {
		c.url = v
	} else {
		c.url = strings.TrimRight(strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_ENDPOINT")), "/") + "/v1/traces"
	}
	u, err := url.Parse(c.url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("OTLP endpoint %q is not an http(s) URL", c.url)
	}

	headers, err := parseOTLPHeaders(otlpEnv(getenv, "HEADERS"))
	if err != nil {
		return nil, err
	}
	c.headers = headers

	if v := otlpEnv(getenv, "TIMEOUT"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms <= 0 {
			return nil, fmt.Errorf("OTLP timeout %q is not a positive number of milliseconds", v)
		}
		c.timeout = time.Duration(ms) * time.Millisecond
	}

	switch v := strings.ToLower(otlpEnv(getenv, "COMPRESSION")); v {
	case "", "none":
	case "gzip":
		c.gzip = true
	default:
		return nil, fmt.Errorf("OTLP compression %q is not supported: use gzip or none", v)
	}

	tlsConf, err := otlpTLS(getenv)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if tlsConf != nil {
		transport.TLSClientConfig = tlsConf
	}
	c.http = &http.Client{Transport: transport}
	return c, nil
}

// parseOTLPHeaders reads the comma-separated key=value list the HEADERS
// variables hold, values percent-decoded. Errors never quote a value: it is
// usually a credential.
func parseOTLPHeaders(s string) (map[string]string, error) {
	headers := map[string]string{}
	if s == "" {
		return headers, nil
	}
	for _, pair := range strings.Split(s, ",") {
		key, value, ok := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, errors.New("OTLP headers: each entry must be key=value")
		}
		v, err := url.PathUnescape(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("OTLP headers: the value of %q is not percent-encoded correctly", key)
		}
		headers[key] = v
	}
	return headers, nil
}

// otlpTLS builds the TLS configuration the CERTIFICATE variables ask for, or
// nil when they ask for none.
func otlpTLS(getenv func(string) string) (*tls.Config, error) {
	ca, cert, key := otlpEnv(getenv, "CERTIFICATE"), otlpEnv(getenv, "CLIENT_CERTIFICATE"), otlpEnv(getenv, "CLIENT_KEY")
	if ca == "" && cert == "" && key == "" {
		return nil, nil
	}
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, fmt.Errorf("OTLP certificate: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("OTLP certificate %s holds no PEM certificate", ca)
		}
		conf.RootCAs = pool
	}
	if (cert == "") != (key == "") {
		return nil, errors.New("OTLP client certificate and client key go together: set both or neither")
	}
	if cert != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, fmt.Errorf("OTLP client certificate: %w", err)
		}
		conf.Certificates = []tls.Certificate{pair}
	}
	return conf, nil
}

func (c *otlpClient) Start(context.Context) error { return nil }

func (c *otlpClient) Stop(context.Context) error {
	c.http.CloseIdleConnections()
	return nil
}

// UploadTraces posts spans as one export request. TracesData is the wire
// twin of ExportTraceServiceRequest (field 1, the resource spans), which
// lives in the package with the gRPC stubs. A refusal the collector marks
// transient (429, 502, 503, 504) or a dropped connection is retried with
// backoff, honouring Retry-After, until the export's timeout; a refused
// connection is not.
func (c *otlpClient) UploadTraces(ctx context.Context, spans []*tracepb.ResourceSpans) error {
	body, err := proto.Marshal(&tracepb.TracesData{ResourceSpans: spans})
	if err != nil {
		return fmt.Errorf("encoding spans: %w", err)
	}
	if c.gzip {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		body = buf.Bytes()
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	backoff := 500 * time.Millisecond
	for {
		wait, err := c.post(ctx, body)
		if err == nil {
			return nil
		}
		if wait < 0 {
			return err
		}
		if wait == 0 {
			wait = backoff
			backoff = min(2*backoff, 5*time.Second)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (gave up: %v)", err, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// post sends one request. On failure wait says what to do: negative means
// the failure is final, zero retry after the usual backoff, positive retry
// after that long (the collector's Retry-After).
func (c *otlpClient) post(ctx context.Context, body []byte) (wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return -1, err
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("User-Agent", c.userAgent)
	if c.gzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Nothing listening is not worth waiting out: a run would only end
		// late. A reset or a timeout may pass, so those are retried.
		if ctx.Err() != nil || errors.Is(err, syscall.ECONNREFUSED) {
			return -1, err
		}
		return 0, err
	}
	// Drain so the connection is reused; the body (a partial-success report
	// or a status) is not surfaced.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return 0, nil
	}
	err = fmt.Errorf("OTLP collector at %s answered %s", c.url, resp.Status)
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		if s, perr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); perr == nil && s > 0 {
			return time.Duration(s) * time.Second, err
		}
		return 0, err
	}
	return -1, err
}
