package interpreter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// defaultSpawnConcurrency bounds how many spawned agent goroutines may be
// inside their underlying subprocess/HTTP call at once when a pipeline does
// not set `spawn: { max_concurrency: N }` and the statement has no
// `concurrency N` clause of its own.
const defaultSpawnConcurrency = 4

// spawnHandle is the value a `spawn name = Agent.run(...)` statement binds:
// an opaque reference to one background agent call. Its result/error are not
// readable until a `wait` (or the step's end auto-drain) has joined it; the
// field accessor in applyTrailers surfaces them as `.result`, `.ok`,
// `.error`, `.status`, `.duration_ms`.
type spawnHandle struct {
	id        int
	agentName string
	done      chan struct{}
	cancel    context.CancelFunc
	buf       *bytes.Buffer // this goroutine's stdout, flushed in spawn order on join

	mu       sync.Mutex
	result   string
	err      error
	started  time.Time
	finished time.Time
	flushed  bool
}

// finish records the outcome of the underlying agent call exactly once.
func (h *spawnHandle) finish(result string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.finished.IsZero() {
		return
	}
	h.result = result
	h.err = err
	h.finished = time.Now()
}

// flush copies this handle's captured output to out the first time it is
// called and reports whether it did (so a caller can pair it with a
// one-time "not awaited" warning). Safe to call after the goroutine has
// closed done — no more writes to buf can happen then.
func (h *spawnHandle) flush(out io.Writer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.flushed {
		return false
	}
	h.flushed = true
	if h.buf.Len() > 0 && out != nil {
		_, _ = out.Write(h.buf.Bytes())
	}
	return true
}

// handleField resolves `handle.<field>` for the five readable fields. Before
// the handle is joined every field but `status` ("pending") reads as a zero
// value rather than erroring, so `wait any` / `wait N of` code can branch on
// `.ok` for the losers without a guard.
func handleField(h *spawnHandle, field string) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	done := !h.finished.IsZero()
	switch field {
	case "result":
		return h.result, nil
	case "ok":
		return done && h.err == nil, nil
	case "error":
		if h.err == nil {
			return "", nil
		}
		return h.err.Error(), nil
	case "status":
		switch {
		case !done:
			return "pending", nil
		case h.err == nil:
			return "done", nil
		case errors.Is(h.err, context.Canceled), errors.Is(h.err, context.DeadlineExceeded):
			return "cancelled", nil
		default:
			return "failed", nil
		}
	case "duration_ms":
		if !done {
			return float64(0), nil
		}
		return float64(h.finished.Sub(h.started).Milliseconds()), nil
	default:
		return nil, fmt.Errorf("task value has no field %q (expected result, ok, error, status, or duration_ms)", field)
	}
}

// SpawnSem holds the run-wide limits on concurrent `spawn`ed agent calls for
// one pipeline run. It is created once per run (NewSpawnSem) and shared by
// every step's registry.
//
// A spawn statement without its own `concurrency N` clause takes a slot in
// shared — the deprecated `spawn: { max_concurrency: N }` value, else
// defaultSpawnConcurrency. A statement with the clause is bounded by its own
// N instead, and additionally by shared only when the pipeline declared
// `spawn: { max_concurrency }` explicitly (ceiling): the default exists to
// bound statements that state no limit, not to cap one that does.
type SpawnSem struct {
	shared  chan struct{}
	ceiling bool
}

// NewSpawnSem builds the run-wide spawn limits. A positive maxConcurrency is
// the declared `spawn: { max_concurrency: N }` ceiling; a non-positive one
// means the block is absent and defaultSpawnConcurrency applies to
// statements that state no limit of their own.
func NewSpawnSem(maxConcurrency int) *SpawnSem {
	if maxConcurrency <= 0 {
		return &SpawnSem{shared: make(chan struct{}, defaultSpawnConcurrency)}
	}
	return &SpawnSem{shared: make(chan struct{}, maxConcurrency), ceiling: true}
}

// slots returns the semaphores one call must hold, in acquisition order: the
// statement's own (local, nil without a `concurrency` clause) first, then the
// run-wide one when it applies. A fixed order keeps the two from deadlocking.
func (s *SpawnSem) slots(local chan struct{}) []chan struct{} {
	if local == nil {
		return []chan struct{}{s.shared}
	}
	if s.ceiling {
		return []chan struct{}{local, s.shared}
	}
	return []chan struct{}{local}
}

// spawnRegistry tracks every handle created in one step execution and shares
// the run-wide concurrency limits. It lives on evalCtx.spawns, set only by
// RunStep, which is what confines `spawn` to a step body.
type spawnRegistry struct {
	mu      sync.Mutex
	handles []*spawnHandle
	lastID  int
	sem     *SpawnSem
}

func (r *spawnRegistry) register(h *spawnHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastID++
	h.id = r.lastID
	r.handles = append(r.handles, h)
}

// spawn starts agent's `.run(...)` call on a background goroutine and
// returns its handle immediately. The parent env is deep-copied at this
// point so the goroutine never races the step's later assignments; the
// goroutine gets a cancellable context so `wait` timeout / fail-fast can
// abort the subprocess. local is the statement's own `concurrency N`
// semaphore, nil when it has none.
//
// run is the call itself, given the goroutine's own context: an agent's
// `.run(...)`, or a router's, which picks its agent there too (spawnTarget).
func (r *spawnRegistry) spawn(ctx *evalCtx, agentName string, run func(*evalCtx) (string, error), local chan struct{}) *spawnHandle {
	snapshot := deepCopyEnv(ctx.env)
	for k, v := range ctx.pipelineEnv {
		if _, shadowed := snapshot[k]; !shadowed {
			snapshot[k] = deepCopyValue(v)
		}
	}

	childCtx, cancel := context.WithCancel(goctxOf(ctx))
	h := &spawnHandle{
		agentName: agentName,
		done:      make(chan struct{}),
		cancel:    cancel,
		buf:       &bytes.Buffer{},
		started:   time.Now(),
	}
	r.register(h)

	hctx := *ctx
	hctx.env = snapshot
	hctx.pipelineEnv = nil
	hctx.mem = ctx.mem.snapshot()
	hctx.out = h.buf
	hctx.goctx = childCtx
	hctx.inSpawn = true
	hctx.spawns = nil

	go func() {
		defer close(h.done)
		defer func() {
			if rec := recover(); rec != nil {
				h.finish("", fmt.Errorf("spawned agent %q panicked: %v", agentName, rec))
			}
		}()

		for _, sem := range r.sem.slots(local) {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-childCtx.Done():
				h.finish("", childCtx.Err())
				return
			}
		}
		if err := childCtx.Err(); err != nil {
			h.finish("", err)
			return
		}

		resp, err := run(&hctx)
		h.finish(resp, err)
	}()

	return h
}

// drainAtStepEnd joins every handle the step never waited on (RunStep defers
// this), flushing their output in spawn order and printing one warning line
// per handle that failed unnoticed. When cancelPending is set — the step is
// unwinding on a genuine error — it cancels the stragglers first instead of
// blocking on work the step will never use; on a normal finish it lets them
// run to completion. Either way, no spawned goroutine outlives the step.
func (r *spawnRegistry) drainAtStepEnd(out io.Writer, cancelPending bool) {
	r.mu.Lock()
	pending := append([]*spawnHandle(nil), r.handles...)
	r.mu.Unlock()

	if cancelPending {
		for _, h := range pending {
			h.cancel()
		}
	}
	for _, h := range pending {
		<-h.done
	}
	for _, h := range pending {
		if h.flush(out) && h.err != nil && !cancelPending {
			fmt.Fprintf(out, "warning: spawned agent %q was not awaited and failed: %v\n", h.agentName, h.err)
		}
	}
}

// execSpawn runs a `spawn name [concurrency N] = Agent.run(...)` statement:
// it validates the context and target, starts the background call, and binds
// the handle. With
// a trailing `for <var> in <expr>` clause it fans out — one background call
// per element of the array <expr>, with <var> bound to that element while the
// call's arguments are built — and binds name to an []any of the handles in
// element order.
func execSpawn(ctx *evalCtx, stmt *ast.SpawnStmt) error {
	if ctx.spawns == nil {
		return fmt.Errorf("spawn is only valid inside a pipeline step")
	}
	if ctx.inSpawn {
		return fmt.Errorf("spawn %q: a spawned agent cannot spawn again", stmt.Name)
	}
	name, run, ok := spawnTarget(ctx, stmt.Call)
	if !ok {
		return fmt.Errorf("spawn %q: right-hand side must be an <Agent>.run(...) or <Router>.run(...) call", stmt.Name)
	}

	var local chan struct{}
	if stmt.Concurrency != "" {
		n, err := strconv.Atoi(stmt.Concurrency)
		if err != nil || n <= 0 {
			return fmt.Errorf("spawn %q: concurrency %q is not a positive integer (e.g. concurrency 2)", stmt.Name, stmt.Concurrency)
		}
		// One semaphore per execution of the statement: the limit bounds
		// this statement's calls, not every statement of the step.
		local = make(chan struct{}, n)
	}

	if stmt.Iterable == nil {
		ctx.env[stmt.Name] = ctx.spawns.spawn(ctx, name, run, local)
		return nil
	}

	iter, err := evalExpr(ctx, stmt.Iterable)
	if err != nil {
		return err
	}
	items, ok := iter.([]any)
	if !ok {
		return fmt.Errorf("spawn %q: `for %s in ...` needs an array, got %s", stmt.Name, stmt.EachVar, typeName(iter))
	}

	// Each spawn snapshots ctx.env synchronously (deepCopyEnv, before the
	// goroutine starts), so binding EachVar in place per iteration and
	// restoring it afterwards is enough to give every handle its own element.
	prev, had := ctx.env[stmt.EachVar]
	handles := make([]any, len(items))
	for i, it := range items {
		ctx.env[stmt.EachVar] = it
		handles[i] = ctx.spawns.spawn(ctx, name, run, local)
	}
	if had {
		ctx.env[stmt.EachVar] = prev
	} else {
		delete(ctx.env, stmt.EachVar)
	}
	ctx.env[stmt.Name] = handles
	return nil
}

// spawnTarget matches the only shapes `spawn`'s right-hand side accepts — a
// bare `<Agent>.run(<call>)`, or `<Router>.run(<call>)` / the older
// `<Router>.delegate(<call>)` — and returns the name the handle reports and
// the call to make on the spawned goroutine. A router decides there, per
// call, so a fan-out routes each element on its own.
func spawnTarget(ctx *evalCtx, e *ast.Expr) (string, func(*evalCtx) (string, error), bool) {
	pf := ast.BarePostfix(e)
	if pf == nil || pf.Primary == nil || pf.Primary.Ident == "" {
		return "", nil, false
	}
	if len(pf.Ops) != 2 || pf.Ops[1].Call == nil {
		return "", nil, false
	}
	name, member, call := pf.Primary.Ident, pf.Ops[0].Member, pf.Ops[1].Call
	if member == "run" {
		if agent, ok := findAgent(ctx.prog, name); ok {
			return name, func(c *evalCtx) (string, error) { return runAgent(c, name, agent, call, 0) }, true
		}
	}
	if member == "run" || member == "delegate" {
		if router, ok := findRouter(ctx.prog, name); ok {
			return name, func(c *evalCtx) (string, error) { return runRouterDelegate(c, name, member, router, call, 0) }, true
		}
	}
	return "", nil, false
}

// execWait runs a `wait ...` statement: it resolves the named handles, reads
// the mode and options, and delegates to waitHandles.
func execWait(ctx *evalCtx, stmt *ast.WaitStmt) error {
	if ctx.spawns == nil {
		return fmt.Errorf("wait is only valid inside a pipeline step")
	}
	if len(stmt.Names) == 0 {
		return fmt.Errorf("wait: name at least one spawned handle")
	}

	handles := make([]*spawnHandle, 0, len(stmt.Names))
	seenName := make(map[string]bool, len(stmt.Names))
	seenHandle := make(map[*spawnHandle]bool, len(stmt.Names))
	add := func(h *spawnHandle) {
		if seenHandle[h] {
			return
		}
		seenHandle[h] = true
		handles = append(handles, h)
	}
	for _, n := range stmt.Names {
		if seenName[n] {
			return fmt.Errorf("wait: handle %q listed twice", n)
		}
		seenName[n] = true
		v, ok := ctx.env[n]
		if !ok {
			return fmt.Errorf("wait: %q is not a spawned handle in this step", n)
		}
		switch t := v.(type) {
		case *spawnHandle:
			add(t)
		case []any:
			// A fan-out `spawn xs = ... for i in ...` binds an array of handles.
			for j, el := range t {
				h, ok := el.(*spawnHandle)
				if !ok {
					return fmt.Errorf("wait: %q[%d] is a %s, not a spawned handle", n, j, typeName(el))
				}
				add(h)
			}
		default:
			return fmt.Errorf("wait: %q is a %s, not a spawned handle", n, typeName(v))
		}
	}
	// An empty fan-out (`spawn xs = ... for x in []`) leaves nothing to join;
	// waitHandles no-ops on an empty slice, so a plain `wait xs` succeeds. A
	// `wait N of xs` still fails below on the quorum-vs-count check.

	opts := waitOptions{mode: waitAll}
	if stmt.Any {
		opts.mode = waitAny
	}
	if stmt.Quorum != "" {
		q, err := strconv.Atoi(stmt.Quorum)
		if err != nil || q < 1 {
			return fmt.Errorf("wait: quorum count %q must be a positive integer", stmt.Quorum)
		}
		if q > len(handles) {
			return fmt.Errorf("wait %d of %d: quorum exceeds the number of handles", q, len(handles))
		}
		opts.mode = waitQuorum
		opts.quorum = q
	}

	for _, o := range stmt.Opts {
		switch {
		case o.Collect:
			if opts.mode != waitAll {
				return fmt.Errorf("wait: collect only applies to a plain `wait`")
			}
			opts.collect = true
		case o.Key == "timeout":
			d, err := waitTimeout(ctx, o.Value)
			if err != nil {
				return err
			}
			opts.timeout = d
		case o.Key == "on_error":
			// The deprecated spelling of `collect`.
			s, ok := ast.StringValue(o.Value)
			if !ok {
				return fmt.Errorf("wait: on_error: must be a string")
			}
			if s != "collect" {
				return fmt.Errorf("wait: on_error: only \"collect\" is supported (write `collect`)")
			}
			if opts.mode != waitAll {
				return fmt.Errorf("wait: collect only applies to a plain `wait`")
			}
			opts.collect = true
		}
	}

	return waitHandles(ctx, handles, opts)
}

// waitTimeout reads a wait's `timeout` clause: a duration literal, or an
// expression yielding what an agent's `timeout:` takes (durationFromValue —
// a duration string or a number of seconds), so the deadline can come from
// configuration: `wait reviews timeout env("REVIEW_TIMEOUT", "90s")`. A
// computed value must be positive — 0 would silently mean no deadline. A
// literal of another kind (`timeout "soon"`) is an error, as lint says.
func waitTimeout(ctx *evalCtx, e *ast.Expr) (time.Duration, error) {
	if d, ok := ast.DurationValue(e); ok {
		return d, nil
	}
	if !ast.Computed(e) {
		return 0, fmt.Errorf("wait: %s", waitTimeoutLiteralMessage)
	}
	v, err := evalExpr(ctx, e)
	if err != nil {
		return 0, fmt.Errorf("wait: timeout: %w", err)
	}
	d, err := durationFromValue(v)
	if err != nil {
		return 0, fmt.Errorf("wait: timeout %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("wait: timeout must be a positive duration, got %s", d)
	}
	return d, nil
}

// waitTimeoutLiteralMessage is the error for a `wait ... timeout` literal
// that is not a duration; lint.checkWaitOpts reports the same text.
const waitTimeoutLiteralMessage = "timeout must be a duration (e.g. timeout 30s) or an expression yielding one (e.g. timeout env(\"T\", \"30s\"))"

type waitMode int

const (
	waitAll waitMode = iota
	waitAny
	waitQuorum
)

type waitOptions struct {
	mode    waitMode
	quorum  int
	timeout time.Duration
	collect bool // wait-all only: never fail the step, leave outcomes on the handles
}

// waitHandles blocks until the requested join condition is met, then flushes
// every handle's captured output to ctx.out in spawn order. On timeout, on a
// fail-fast error, or once a decisive result is in, it cancels the handles
// that are still running before returning.
func waitHandles(ctx *evalCtx, handles []*spawnHandle, opts waitOptions) error {
	if len(handles) == 0 {
		return nil
	}

	base := goctxOf(ctx)
	tctx := base
	if opts.timeout > 0 {
		var tcancel context.CancelFunc
		tctx, tcancel = context.WithTimeout(base, opts.timeout)
		defer tcancel()
	}

	events := make(chan int, len(handles))
	for i, h := range handles {
		go func(i int, h *spawnHandle) {
			<-h.done
			events <- i
		}(i, h)
	}

	finalize := func(retErr error) error {
		cancelAll(handles)
		for _, h := range handles {
			<-h.done
		}
		flushInOrder(handles, ctx.out)
		return retErr
	}

	timedOut := func() error {
		return finalize(fmt.Errorf("wait: timed out after %s", opts.timeout))
	}

	remaining := len(handles)
	var successes, failures int

	for remaining > 0 {
		select {
		case <-tctx.Done():
			if errors.Is(tctx.Err(), context.DeadlineExceeded) {
				return timedOut()
			}
			return finalize(tctx.Err())
		case i := <-events:
			remaining--
			h := handles[i]
			ok := h.err == nil
			if ok {
				successes++
			} else {
				failures++
			}

			switch opts.mode {
			case waitAll:
				if !opts.collect && !ok {
					return finalize(fmt.Errorf("%s.spawn: %w", h.agentName, h.err))
				}
			case waitAny:
				if ok {
					return finalize(nil)
				}
			case waitQuorum:
				if successes >= opts.quorum {
					return finalize(nil)
				}
				if failures > len(handles)-opts.quorum {
					return finalize(fmt.Errorf("wait %d of %d: quorum impossible, %d already failed",
						opts.quorum, len(handles), failures))
				}
			}
		}
	}

	// Every handle finished without a decisive early return.
	switch opts.mode {
	case waitAny:
		return finalize(fmt.Errorf("wait any: all %d spawned agents failed", len(handles)))
	case waitQuorum:
		if successes < opts.quorum {
			return finalize(fmt.Errorf("wait %d of %d: only %d succeeded", opts.quorum, len(handles), successes))
		}
	}
	flushInOrder(handles, ctx.out)
	return nil
}

func cancelAll(handles []*spawnHandle) {
	for _, h := range handles {
		h.cancel()
	}
}

func flushInOrder(handles []*spawnHandle, out io.Writer) {
	for _, h := range handles {
		h.flush(out)
	}
}

func deepCopyEnv(env Env) Env {
	clones := map[*value.Ref]*value.Ref{} // one clone per ref across the env
	out := make(Env, len(env))
	for k, v := range env {
		out[k] = value.CloneRefs(v, clones)
	}
	return out
}

// deepCopyValue clones the JSON-shaped part of a value (arrays and objects)
// so a spawned goroutine reading it cannot observe the parent step mutating
// the same structure afterwards. Scalars are immutable; a *Closure or other
// interpreter pointer is shared by reference (documented limitation).
func deepCopyValue(v any) any {
	// Refs are cloned too (keeping their IDs): the snapshot is read from
	// another goroutine while the step goes on mutating its own objects.
	return value.CloneRefs(v, map[*value.Ref]*value.Ref{})
}
