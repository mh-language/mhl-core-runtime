package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
)

// telemetryFlush bounds how long a command waits, on its way out, for the
// spans still queued to reach the collector.
const telemetryFlush = 5 * time.Second

// startTelemetry turns trace export on when the environment asks for it (see
// telemetry.Init) and returns the func that flushes it, to defer. A bad
// configuration is reported on errw and leaves export off: a run never fails
// for want of its traces.
func startTelemetry(errw io.Writer) (flush func()) {
	shutdown, err := telemetry.Init(context.Background(), Version, errw)
	if err != nil {
		fmt.Fprintf(errw, "mhl: tracing off: %v\n", err)
		return func() {}
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetryFlush)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			fmt.Fprintf(errw, "mhl: flushing traces: %v\n", err)
		}
	}
}
