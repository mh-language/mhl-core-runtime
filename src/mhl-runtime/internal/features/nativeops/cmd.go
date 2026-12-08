// Package nativeops implements the fixed cmd/git/fs/http operations a
// `tool` method body can call (language-design.md §7 "Ferramentas
// Nativas"), e.g. `cmd.exec(...)`, `git.diff(...)`, `fs.read(...)`,
// `http.post(...)`. Each function here is deliberately thin: it holds no
// MHL-specific concepts (no AST, no Env) — internal/engine/interpreter/tool.go is what
// evaluates a tool method's arguments and calls into this package.
package nativeops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
)

// ExecOptions configures a cmd.exec call, or every command of a
// cmd.exec_all batch.
type ExecOptions struct {
	// Dir, when non-empty, is the working directory the process starts in —
	// as `cd dir && command` would, so a relative command path (`./gradlew`)
	// is found under dir too. A relative dir is resolved against mhl's own
	// working directory. "" inherits mhl's working directory.
	Dir string

	// Timeout bounds each command; <= 0 means no deadline. When it elapses
	// the command's whole process tree is killed.
	Timeout time.Duration

	// TimeoutResult turns a command's own Timeout elapsing from an error into
	// a result: {stdout, stderr} as captured until the kill, exit_code -1 and
	// timed_out true. Every other result then carries timed_out false. A
	// run-level cancel or a step's `timeout` still raises: only this
	// command's deadline is turned into a value.
	TimeoutResult bool

	// Env shapes each command's environment (`env:`, `env_remove:`,
	// `env_clear:`); the zero value inherits mhl's. Validated by the caller.
	Env tools.Env

	// Sandbox, when set, runs each command in a fresh container with Dir
	// (or mhl's working directory) mounted as its working directory — see
	// tools.Sandbox. Only Env.Set reaches it.
	Sandbox *tools.Sandbox
}

// Exec runs command — split on whitespace, no shell quoting/expansion, the
// same simplicity internal/tools.Cmd.Exec already has (it takes a bare
// name plus args, not a shell string) — and returns its captured output as
// a structured value: {"stdout", "stderr", "exit_code"}.
//
// A non-zero exit is not itself an error: the caller (a .mh pipeline)
// inspects exit_code, the same way an `agent.run` caller never sees a raw
// exec.ExitError either. Only a genuine failure to execute at all (bad
// binary, timeout unless opts.TimeoutResult, a bad dir) errors.
func Exec(ctx context.Context, command string, opts ExecOptions) (map[string]any, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil, fmt.Errorf("cmd.exec: command must not be empty")
	}
	result, err := run(ctx, fields, opts)
	if err != nil {
		return nil, fmt.Errorf("cmd.exec %q: %w", command, err)
	}
	return result, nil
}

// ExecArgs runs argv[0] with argv[1:] as its arguments, with no whitespace
// splitting or shell quoting — unlike Exec, each element is passed through
// to exec.Command verbatim, so an argument containing spaces (e.g. a git
// commit message) survives intact. opts is as in Exec.
func ExecArgs(ctx context.Context, argv []string, opts ExecOptions) (map[string]any, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("cmd.exec: argv must not be empty")
	}
	result, err := run(ctx, argv, opts)
	if err != nil {
		return nil, fmt.Errorf("cmd.exec %q: %w", argv, err)
	}
	return result, nil
}

// timedOutExitCode is a timed-out command's exit_code under
// ExecOptions.TimeoutResult — the same on every platform, whatever status
// the killed process reported (-1 for a signal on Unix, the job's
// termination code on Windows).
const timedOutExitCode = -1

// run executes argv and shapes the result; a non-zero exit is part of the
// result, not an error.
func run(ctx context.Context, argv []string, opts ExecOptions) (map[string]any, error) {
	parent := ctx
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	result, err := tools.Cmd{Dir: opts.Dir, Env: opts.Env, Sandbox: opts.Sandbox}.Exec(ctx, argv[0], argv[1:]...)
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		// Only this command's own deadline becomes a value: the parent
		// ending (run cancel, step timeout) still stops everything.
		if opts.TimeoutResult && opts.Timeout > 0 && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return map[string]any{
				"stdout":    result.Stdout,
				"stderr":    result.Stderr,
				"exit_code": float64(timedOutExitCode),
				"timed_out": true,
			}, nil
		}
		return nil, err
	}
	out := map[string]any{
		"stdout":    result.Stdout,
		"stderr":    result.Stderr,
		"exit_code": float64(result.ExitCode),
	}
	if opts.TimeoutResult {
		out["timed_out"] = false
	}
	return out, nil
}

// ResolveDir validates cmd.exec's `cwd:` before any process starts: "" stays
// "" (inherit mhl's working directory); anything else is made absolute
// against mhl's working directory and must be an existing directory. A bad
// dir is an error — like a missing binary, the command never ran — rather
// than a non-zero exit_code to inspect.
func ResolveDir(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("cwd %q: %w", dir, err)
	}
	info, err := os.Stat(abs)
	switch {
	case os.IsNotExist(err):
		return "", fmt.Errorf("cwd not found: %s", abs)
	case err != nil:
		return "", fmt.Errorf("cwd %s: %w", abs, err)
	case !info.IsDir():
		return "", fmt.Errorf("cwd is not a directory: %s", abs)
	}
	return abs, nil
}

// ExecAll runs each argv in commands concurrently — one goroutine per
// command, the same per-child process-group isolation Exec/ExecArgs
// already have via tools.Exec — and returns their results in the same
// order as commands, not completion order, so a caller can zip result[i]
// back to commands[i] (e.g. lint/typecheck/tests as independent verify
// gates that all fan out and get AND'd together, the diamond pattern
// Flows.Development's TryParallelConfiguredVerify uses). timeout applies
// per command, not to the whole batch — commands don't share a deadline.
//
// A non-zero exit in any command is not itself an error (same philosophy
// as Exec/ExecArgs: the caller inspects each result's exit_code); only a
// genuine failure to launch some command aborts the whole batch, since
// that's an infra/config problem, not a normal "verify failed" outcome. A
// command's timeout aborts it too, unless opts.TimeoutResult makes it that
// command's result. opts applies to every command, as in Exec.
func ExecAll(ctx context.Context, commands [][]string, opts ExecOptions) ([]map[string]any, error) {
	results := make([]map[string]any, len(commands))
	errs := make([]error, len(commands))
	var wg sync.WaitGroup
	for i, argv := range commands {
		wg.Add(1)
		go func(i int, argv []string) {
			defer wg.Done()
			result, err := ExecArgs(ctx, argv, opts)
			results[i] = result
			errs[i] = err
		}(i, argv)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("cmd.exec_all[%d]: %w", i, err)
		}
	}
	return results, nil
}
