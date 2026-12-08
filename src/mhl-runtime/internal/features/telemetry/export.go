package telemetry

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// SpanData is a finished span as a sink receives it: plain JSON, the same
// shape an extension of kind "telemetry" gets in its `export` call.
type SpanData struct {
	TraceID      string `json:"trace_id"`                 // 32 lower-case hex digits
	SpanID       string `json:"span_id"`                  // 16 lower-case hex digits
	ParentSpanID string `json:"parent_span_id,omitempty"` // absent on a trace's root span
	TraceState   string `json:"trace_state,omitempty"`    // W3C tracestate, as received
	Name         string `json:"name"`
	Start        int64  `json:"start_unix_nano"`
	End          int64  `json:"end_unix_nano"`
	// Attributes hold strings, numbers and booleans, keyed as in attrs.go.
	Attributes map[string]any `json:"attributes,omitempty"`
	Status     string         `json:"status"`          // StatusOK or StatusError
	Error      string         `json:"error,omitempty"` // the failure, redacted
}

// A span's Status.
const (
	StatusOK    = "ok"
	StatusError = "error"
)

// Sink receives finished spans in batches. Export is called from one
// goroutine at a time; Close once, after the last Export.
type Sink interface {
	Export(ctx context.Context, spans []SpanData) error
	Close(ctx context.Context) error
}

// current is the exporter spans started from now on go to; nil records
// nothing.
var current atomic.Pointer[Exporter]

// Batching and back-pressure. A run never waits on its traces: a span that
// finds the queue full is dropped and counted.
const (
	queueSize     = 4096
	batchSize     = 512
	batchInterval = time.Second
	exportTimeout = 10 * time.Second
)

// Exporter batches finished spans to a Sink on its own goroutine.
type Exporter struct {
	sink    Sink
	errw    io.Writer
	queue   chan SpanData
	flushes chan chan struct{}
	stop    chan struct{}
	done    chan struct{}
	stopped atomic.Bool
	dropped atomic.Int64
	once    sync.Once

	failing bool // the last export failed; only the exporter goroutine reads it
}

// Install makes sink the destination of every span started from now on and
// returns its exporter, to Shutdown when the process is done. Failures are
// reported on errw, redacted, and never reach a run.
func Install(sink Sink, errw io.Writer) *Exporter {
	e := &Exporter{
		sink:    sink,
		errw:    errw,
		queue:   make(chan SpanData, queueSize),
		flushes: make(chan chan struct{}),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go e.loop()
	current.Store(e)
	return e
}

func (e *Exporter) enqueue(d SpanData) {
	if e.stopped.Load() {
		return
	}
	select {
	case e.queue <- d:
	default:
		e.dropped.Add(1)
	}
}

func (e *Exporter) loop() {
	defer close(e.done)
	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()
	batch := make([]SpanData, 0, batchSize)
	send := func() {
		if len(batch) > 0 {
			e.export(batch)
			batch = make([]SpanData, 0, batchSize)
		}
	}
	drain := func() {
		for {
			select {
			case d := <-e.queue:
				batch = append(batch, d)
				if len(batch) == batchSize {
					send()
				}
			default:
				send()
				return
			}
		}
	}
	for {
		select {
		case d := <-e.queue:
			batch = append(batch, d)
			if len(batch) == batchSize {
				send()
			}
		case <-ticker.C:
			send()
		case ack := <-e.flushes:
			drain()
			close(ack)
		case <-e.stop:
			drain()
			return
		}
	}
}

func (e *Exporter) export(batch []SpanData) {
	ctx, cancel := context.WithTimeout(context.Background(), exportTimeout)
	defer cancel()
	err := e.sink.Export(ctx, batch)
	switch {
	case err != nil && !e.failing:
		e.failing = true
		fmt.Fprintf(e.errw, "mhl: telemetry: exporting %d span(s): %s (further failures are not reported until an export succeeds)\n",
			len(batch), auth.Redact(err.Error()))
	case err == nil && e.failing:
		e.failing = false
		fmt.Fprintln(e.errw, "mhl: telemetry: exporting again")
	}
}

// Flush exports every span ended so far, waiting at most until ctx ends.
func (e *Exporter) Flush(ctx context.Context) error {
	ack := make(chan struct{})
	select {
	case e.flushes <- ack:
	case <-e.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-ack:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Shutdown stops recording into e, exports what is queued and closes the
// sink, waiting at most until ctx ends: an unreachable backend cannot hold
// the process open. Spans dropped for a full queue are reported on errw.
func (e *Exporter) Shutdown(ctx context.Context) error {
	var err error
	e.once.Do(func() {
		current.CompareAndSwap(e, nil)
		e.stopped.Store(true)
		close(e.stop)
		select {
		case <-e.done:
		case <-ctx.Done():
			err = ctx.Err()
			return
		}
		if n := e.dropped.Load(); n > 0 {
			fmt.Fprintf(e.errw, "mhl: telemetry: dropped %d span(s): the sink could not keep up\n", n)
		}
		err = e.sink.Close(ctx)
	})
	return err
}
