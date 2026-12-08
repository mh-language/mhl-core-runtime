// Package tools implements native runtime tools.
package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrTimeout is wrapped by the error Cmd.Exec returns when Cmd.Timeout
// elapsed before the command exited. It deliberately does not wrap
// context.DeadlineExceeded: a per-execution timeout is an ordinary failure a
// retry policy may choose to repeat (traffic.Retrier never repeats a
// cancelled/expired context, which is reserved for run- and step-level
// deadlines that must stop everything).
var ErrTimeout = errors.New("timeout")

// DefaultKillGrace is how long a timed-out command is given, between the
// polite termination request and the forced kill, to flush its final state —
// the value callers use when their configuration says nothing.
const DefaultKillGrace = 10 * time.Second

// Result contains captured subprocess output and its exit status.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Cmd is the command execution tool.
type Cmd struct {
	// Stdout, when set, receives a copy of the subprocess's stdout as it
	// arrives — alongside (not instead of) the buffer captured into
	// Result.Stdout — so a caller can stream output (e.g. append it to a log
	// file incrementally) instead of only seeing it once the process exits.
	Stdout io.Writer

	// Dir, when non-empty, is the working directory the subprocess starts
	// in (exec.Cmd.Dir — a plain chdir in the child on every platform, no
	// shell involved). Empty inherits the caller's.
	Dir string

	// Stdin, when non-empty, is written to the subprocess's standard input
	// in full before Exec waits for it to exit. This is how a caller (e.g.
	// an agent's `stdin:` property) hands the child process large content —
	// a prompt, a schema — without it ever becoming part of argv, which on
	// Windows is capped at ~32,767 characters by CreateProcess regardless of
	// how much memory is available. Empty leaves the child's stdin attached
	// to the null device, unchanged from before this field existed.
	Stdin string

	// Timeout, when positive, bounds this one execution. When it elapses the
	// whole process tree is asked to terminate (SIGTERM to the process group
	// on Unix), given KillGrace to exit on its own, then killed (SIGKILL to
	// the group; on Windows the tree is terminated immediately, there being
	// no console-less equivalent of SIGTERM). Exec then returns an error
	// wrapping ErrTimeout — whatever the command's own exit code was — along
	// with the output captured up to that point. Zero means no limit.
	Timeout time.Duration

	// KillGrace is the wait between the termination request and the forced
	// kill after Timeout elapses. Zero kills immediately; callers that want
	// the default pass DefaultKillGrace.
	KillGrace time.Duration

	// Env shapes the subprocess's environment (see Env); the zero value
	// inherits mhl's. Callers Validate it first. Under Sandbox only Env.Set
	// reaches the command: the container never inherits mhl's environment.
	Env Env

	// Sandbox, when set, runs the command in a fresh container (see
	// Sandbox) with Dir mounted as its working directory, instead of on the
	// host. Timeout, KillGrace and a cancelled context still apply: the
	// runtime forwards the termination request to the command, and the
	// container is force-removed once the command is stopped.
	Sandbox *Sandbox
}

// FormatDuration renders d the way a `.mh` duration literal is written
// (`30m`, `90s`, `1.5h`, `250ms`) rather than Go's `30m0s`, so an error
// message names the deadline exactly as the program declared it.
func FormatDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "0s"
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Second:
		return fmt.Sprintf("%dms", d/time.Millisecond)
	}
	return d.String()
}

// Exec is the package-level convenience form of Cmd.Exec.
func Exec(ctx context.Context, name string, args ...string) (Result, error) {
	return (Cmd{}).Exec(ctx, name, args...)
}
