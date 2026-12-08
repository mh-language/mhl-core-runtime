# mhl-otel

The **official** OpenTelemetry `telemetry` extension for mhl. It sends the spans of mhl runs
to an OpenTelemetry collector or backend over OTLP, using the OpenTelemetry Go exporters'
own clients (`http/protobuf` or `grpc`).

The runtime knows no tracing backend. It records a span per run, step, agent call and
attempt, `cmd`/`git`/`http` operation and extension call, in its own neutral form. It hands
them in batches to the extension that `MHL_TELEMETRY` names. This package is the
OpenTelemetry one. Another backend, or another standard, is another extension of the same
kind, with no change to the runtime.

## Use

```sh
mhl extension install mhl.otel        # once per project (or use a bundle that ships it)
MHL_TELEMETRY=mhl.otel \
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 \
OTEL_SERVICE_NAME=triage \
mhl run flow.mh                        # or: mhl serve mcp --http / mhl serve a2a
```

Nothing in the `.mh` files changes: there is no declaration. The runtime binds this package
itself when `MHL_TELEMETRY=mhl.otel`, from the project lock in the working directory or the
bundle next to the binary.

## Configuration

The standard OpenTelemetry variables, each `OTEL_EXPORTER_OTLP_TRACES_*` over its
`OTEL_EXPORTER_OTLP_*` counterpart:

| Variable | |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Collector base URL (`/v1/traces` is appended for HTTP). Default `http://localhost:4318` (HTTP) or `localhost:4317` (gRPC). |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (default) or `grpc`. `http/json` is not supported. |
| `OTEL_EXPORTER_OTLP_HEADERS` | `key=value` pairs, comma-separated, values percent-encoded (an API key, a tenant). |
| `OTEL_EXPORTER_OTLP_TIMEOUT` | Milliseconds for one export, retries included. Default 10000. |
| `OTEL_EXPORTER_OTLP_COMPRESSION` | `gzip` or `none`. |
| `OTEL_EXPORTER_OTLP_INSECURE` | gRPC without TLS. |
| `OTEL_EXPORTER_OTLP_CERTIFICATE`, `..._CLIENT_CERTIFICATE`, `..._CLIENT_KEY` | PEM files: the collector's CA, and a client certificate for mTLS. |
| `OTEL_SERVICE_NAME` | `service.name`. Default `mhl`. |
| `OTEL_RESOURCE_ATTRIBUTES` | More resource attributes (`deployment.environment=prod,...`). `service.version` defaults to the runtime's version. |
| `OTEL_SDK_DISABLED=true`, `OTEL_TRACES_EXPORTER=none` | Accept spans and send nothing. |

The proxy variables (`HTTPS_PROXY`, `NO_PROXY`, ...) and `SSL_CERT_FILE`/`SSL_CERT_DIR` are
honoured too. The manifest's `permissions.environment` lists every variable above: the
process sees no other part of the environment.

Every trace is exported: there is no sampler. A caller whose `traceparent` marks its trace
as not sampled gets no spans from the runtime, which records nothing under it.

## What a span carries

Spans are `INTERNAL`, under the instrumentation scope `mhl` (version = the runtime's). Their
attributes are the runtime's `mhl.*` keys: workflow, step, status, `goto` target, agent,
engine, fallback, cache hit, attempt, operation, extension. They carry no prompts,
responses, argument values or caller identity. A failed span has status `ERROR` with the
runtime's redacted message, also given as an `exception` event's `exception.message`.

## Wire contract

One operation, `export(spans)`, called by the runtime with a batch of records:

```json
{"trace_id": "4bf9…4736", "span_id": "00f0…02b7", "parent_span_id": "…",
 "trace_state": "…", "name": "mhl.step Build",
 "start_unix_nano": 1765100000000000000, "end_unix_nano": 1765100000500000000,
 "attributes": {"mhl.step": "Build", "mhl.step.index": 1, "mhl.step.status": "ok"},
 "status": "ok", "error": ""}
```

A record with ids that do not parse is dropped and reported in the call's error. The rest of
its batch is still sent.

## Build and test

```sh
make build test vet
make smoke MHL=/path/to/mhl   # fake OTLP/HTTP collector in python3; exit 77 on a runtime without MHL_TELEMETRY
```
