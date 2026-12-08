//go:build !js

package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// pipeDrainDelay bounds how long Exec waits for the stdout/stderr pipes to
// close once the command itself has exited (exec.Cmd.WaitDelay). A
// descendant that escaped the process group (setsid — e.g. Node's
// `detached: true`) can hold them open indefinitely, which would otherwise
// block Wait forever even after the whole group was killed. Only applied when
// Cmd.Timeout is set, so a command without one keeps its historical
// wait-for-every-writer behavior. A var so tests can shorten it.
var pipeDrainDelay = 5 * time.Second

// killRetryInterval is how often killUntilExit repeats the kill while Wait
// has not returned. A var so tests can shorten it.
var killRetryInterval = 50 * time.Millisecond

// Exec starts a command in its own process group and kills that group when the
// context is cancelled, including descendants spawned by the command.
func (c Cmd) Exec(ctx context.Context, name string, args ...string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	env := c.Env
	shown := name
	var container string
	if c.Sandbox != nil {
		var err error
		name, args, env, container, err = c.Sandbox.containerRun(c.Dir, c.Env, name, args)
		if err != nil {
			return Result{}, fmt.Errorf("tools: %w", err)
		}
	}
	if err := checkCommandLineLength(name, args); err != nil {
		return Result{}, fmt.Errorf("tools: %w", err)
	}
	command := exec.Command(name, args...)
	configureProcessGroup(command)
	command.Dir = c.Dir
	command.Env = env.Environ(c.Dir)
	if c.Stdin != "" {
		command.Stdin = strings.NewReader(c.Stdin)
	}
	var stdout, stderr captureBuffer
	var stdoutWriter io.Writer = &stdout
	if c.Stdout != nil {
		stdoutWriter = io.MultiWriter(&stdout, c.Stdout)
	}
	command.Stdout, command.Stderr = stdoutWriter, &stderr
	if c.Timeout > 0 {
		command.WaitDelay = pipeDrainDelay
	}
	if err := command.Start(); err != nil {
		return Result{}, fmt.Errorf("tools: start %q: %w", name, err)
	}
	// From here on an error names the command, not the container runtime
	// that runs it.
	name = shown
	tree := attachProcessTree(command)
	defer tree.release()
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()

	var timeoutC <-chan time.Time
	if c.Timeout > 0 {
		timer := time.NewTimer(c.Timeout)
		defer timer.Stop()
		timeoutC = timer.C
	}
	select {
	case err := <-done:
		err = ignorePipeDrain(err)
		return commandResult(command, stdout.String(), stderr.String(), err), err
	case <-ctx.Done():
		defer c.removeContainer(container)
		err := killUntilExit(tree, done)
		result := commandResult(command, stdout.String(), stderr.String(), err)
		return result, fmt.Errorf("tools: command %q cancelled: %w", name, ctx.Err())
	case <-timeoutC:
		defer c.removeContainer(container)
		err := c.stopAfterTimeout(ctx, tree, done)
		result := commandResult(command, stdout.String(), stderr.String(), err)
		return result, fmt.Errorf("tools: command %q: %w after %s", name, ErrTimeout, FormatDuration(c.Timeout))
	}
}

// removeContainer removes a sandboxed command's container once Exec has
// stopped it (a timeout or a cancel): stopping the runtime's client does not
// stop the container. A no-op without a sandbox.
func (c Cmd) removeContainer(container string) {
	if c.Sandbox != nil {
		c.Sandbox.remove(container)
	}
}

// stopAfterTimeout terminates a timed-out command's process tree: a polite
// request first (when the platform has one and KillGrace allows it), then a
// forced kill once the grace elapses, the command exits, or ctx ends. The
// forced kill is sent even when the command exited on its own during the
// grace, so descendants that ignored the request (still in the group) don't
// outlive it. Returns Wait's error.
func (c Cmd) stopAfterTimeout(ctx context.Context, tree *processTree, done <-chan error) error {
	if c.KillGrace <= 0 || !tree.terminate() {
		return killUntilExit(tree, done)
	}
	grace := time.NewTimer(c.KillGrace)
	defer grace.Stop()
	select {
	case err := <-done:
		tree.kill()
		return err
	case <-grace.C:
	case <-ctx.Done():
	}
	return killUntilExit(tree, done)
}

// killUntilExit force-kills the process tree and keeps killing it until Wait
// returns, then returns Wait's error. One kill is not enough: a group kill
// can miss a child the leader is forking at that very moment. That child
// joins the group just after the signal went out, survives as an orphan, and
// keeps the output pipes open, so Wait would block until it exits on its own
// (a `sh -c "sleep 30; ..."` agent cancelled by `wait any` held the run for
// the full 30s). The group outlives its leader while any member is alive, so
// the next kill reaches it.
func killUntilExit(tree *processTree, done <-chan error) error {
	tree.kill()
	tick := time.NewTicker(killRetryInterval)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-tick.C:
			tree.kill()
		}
	}
}

// ignorePipeDrain treats exec.ErrWaitDelay — the command exited successfully
// but a descendant still held its output pipes after pipeDrainDelay — as
// success: the command itself finished, and the output it wrote is captured.
func ignorePipeDrain(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

func commandResult(command *exec.Cmd, stdout, stderr string, err error) Result {
	code := 0
	if command.ProcessState != nil {
		code = command.ProcessState.ExitCode()
	}
	_ = err
	return Result{Stdout: stdout, Stderr: stderr, ExitCode: code}
}

type captureBuffer struct{ data []byte }

func (b *captureBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
func (b *captureBuffer) String() string { return string(b.data) }
