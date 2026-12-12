// mhl-otel is the official OpenTelemetry `telemetry` extension for mhl. The
// runtime records the spans of a run in its own neutral form and hands them,
// in batches, to the extension MHL_TELEMETRY names, through one operation:
// export(spans). This one translates them to OTLP and sends them to a
// collector or backend with the OpenTelemetry Go exporters' own clients,
// configured by the standard OTEL_* variables.
//
//	MHL_TELEMETRY=mhl.otel OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 mhl run flow.mh
//
// The wire contract is the runtime's extension protocol: newline-delimited
// JSON-RPC on stdin/stdout (initialize, call, shutdown).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	extID      = "mhl.otel"
	extVersion = "0.1.1"
	apiVersion = "1"
)

// shutdownTimeout bounds the flush of the exporter's client on shutdown.
const shutdownTimeout = 5 * time.Second

type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *rpcErr         `json:"error,omitempty"`
}

type rpcErr struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type callParams struct {
	Operation string                     `json:"operation"`
	Args      []json.RawMessage          `json:"args"`
	NamedArgs map[string]json.RawMessage `json:"named_args"`
}

func main() {
	serve(os.Stdin, os.Stdout, newExporter(os.Getenv))
}

// serve answers the host on in/out until it sends shutdown or closes in.
func serve(in io.Reader, out io.Writer, ex *exporter) {
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 0, 64*1024), 64<<20)

	var outMu sync.Mutex
	enc := json.NewEncoder(out)
	send := func(m rpc) { outMu.Lock(); _ = enc.Encode(m); outMu.Unlock() }

	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		ex.stop(ctx)
	}()
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var msg rpc
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			var p struct {
				HostVersion string `json:"host_version"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			ex.setHostVersion(p.HostVersion)
			send(rpc{ID: msg.ID, Result: map[string]any{
				"api_version": apiVersion,
				"extension":   map[string]string{"id": extID, "version": extVersion},
			}})
		case "call":
			wg.Add(1)
			go func() {
				defer wg.Done()
				send(handleCall(ex, msg))
			}()
		case "shutdown":
			return
		}
	}
}

func handleCall(ex *exporter, msg rpc) rpc {
	fail := func(m string) rpc { return rpc{ID: msg.ID, Error: &rpcErr{Message: m}} }
	var p callParams
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return fail("bad params: " + err.Error())
	}
	if p.Operation != "export" {
		return fail("unknown operation " + p.Operation)
	}
	raw, ok := p.NamedArgs["spans"]
	if !ok && len(p.Args) > 0 {
		raw, ok = p.Args[0], true
	}
	if !ok {
		return fail("export: spans is required")
	}
	var spans []span
	if err := json.Unmarshal(raw, &spans); err != nil {
		return fail("export: spans: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), ex.timeout())
	defer cancel()
	if err := ex.export(ctx, spans); err != nil {
		return fail(fmt.Sprintf("export: %v", err))
	}
	return rpc{ID: msg.ID, Result: nil}
}
