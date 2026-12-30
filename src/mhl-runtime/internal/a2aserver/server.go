// Package a2aserver exposes a directory of mhl pipelines/workflows as an
// Agent2Agent (A2A) agent: one skill per declaration, `message/send` starts
// a run as an A2A task, and `tasks/get` / `tasks/cancel` drive its
// lifecycle. Revision 0.2.x — JSON-RPC 2.0 over HTTP, an Agent Card at
// /.well-known/agent-card.json.
//
// Skill selection is explicit (routing option "b"): the caller names the
// skill and passes structured inputs in the message metadata —
//
//	message.metadata.skill  = "<WorkflowName>"   (or params.metadata.skill)
//	message.metadata.input  = { ... }            (validated against the
//	                                              workflow's declared inputs)
//
// A message with no skill runs the only workflow when there is exactly one,
// and is an error otherwise. Text parts are not auto-mapped to inputs.
//
// This is the server counterpart to the A2A client, the official package
// mhl.a2a (src/mhl-packages/mhl.a2a); they share no code.
package a2aserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
)

// ServerVersion is reported in the Agent Card. internal/cli overwrites it
// with the build version at startup.
var ServerVersion = "0"

// protocolVersion is the A2A revision this server implements — Major.Minor
// only, per the spec ("Patch version numbers SHOULD NOT be used in requests,
// responses and Agent Cards"). The 0.2.x line is what deployed A2A agents
// and SDKs speak today; 1.0.0 is a later rename.
const protocolVersion = "0.2"

// taskTTL bounds how long a finished task stays queryable; a message/send
// sweeps anything older.
const taskTTL = time.Hour

// blockingWait caps how long a `configuration.blocking: true` message/send
// holds the HTTP request waiting for the task to reach a terminal state
// before returning the still-working Task.
const blockingWait = 30 * time.Second

// Serve loads every .mh file under dir and serves the A2A agent on addr
// until ctx is done, unauthenticated. It is ServeConfig with a zero Config.
func Serve(ctx context.Context, addr, dir string, logw io.Writer) error {
	return ServeConfig(ctx, addr, dir, Config{}, logw)
}

// ServeConfig is Serve with the operational hardening in cfg applied — a
// shared bearer token, an optional trusted principal header, and a body cap
// (see Config). logw receives the startup line and each task's run output
// (its log() lines, its session/step progress), every line prefixed with
// "[<skill> task=<id>] ". The caller registers session extensions
// (interpreter.SetSessionExtensions) beforehand.
func ServeConfig(ctx context.Context, addr, dir string, cfg Config, logw io.Writer) error {
	if cfg.PublicURL != "" {
		if err := checkPublicURL(cfg.PublicURL); err != nil {
			return err
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	listenURL := "http://" + ln.Addr().String() + "/"
	handler, s, err := buildConfig(dir, listenURL, cfg, logw)
	if err != nil {
		_ = ln.Close()
		return err
	}
	s.logf("mhl serve a2a: %d skill(s) from %s on %s\n", len(s.workflows), dir, listenURL)
	if a, ok := ln.Addr().(*net.TCPAddr); ok && a.IP.IsUnspecified() && cfg.PublicURL == "" {
		s.logf("mhl serve a2a: warning: the Agent Card advertises %s, which other hosts cannot reach — set --public-url / MHL_SERVE_PUBLIC_URL\n", listenURL)
	}

	httpSrv := &http.Server{Handler: handler}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		s.drain(cfg.DrainTimeout)
		sh, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sh)
	}()
	if err := httpSrv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	// Serve returns as soon as Shutdown begins; responses still being written
	// finish only when Shutdown returns.
	<-stopped
	return nil
}

type server struct {
	workflows map[string]execsvc.Workflow
	baseURL   string
	logw      io.Writer
	guard     guard

	// outMu serializes every task's writes to logw (see taskLog).
	outMu sync.Mutex

	// running counts task goroutines; drain waits on it. Add happens under mu
	// with draining checked, so none starts once a drain has begun.
	running sync.WaitGroup

	mu       sync.Mutex
	tasks    map[string]*task
	draining bool
	active   int            // task goroutines executing now
	outcomes map[string]int // terminal state → tasks, for /metrics
}

// build loads dir and returns the HTTP handler plus the server (exposed for
// tests via Handler). baseURL is what the Agent Card advertises as its
// endpoint.
func build(dir, baseURL string, logw io.Writer) (http.Handler, *server, error) {
	return buildConfig(dir, baseURL, Config{}, logw)
}

func buildConfig(dir, baseURL string, cfg Config, logw io.Writer) (http.Handler, *server, error) {
	wf, err := execsvc.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	if cfg.PublicURL != "" {
		baseURL = cfg.PublicURL
	}
	s := &server{workflows: wf, baseURL: baseURL, logw: logw, tasks: map[string]*task{}, outcomes: map[string]int{}, guard: newGuard(cfg)}
	mux := http.NewServeMux()
	s.registerOps(mux)
	// Current convention is /.well-known/agent-card.json; earlier 0.2.x
	// clients look for /.well-known/agent.json — serve both.
	mux.HandleFunc("/.well-known/agent-card.json", s.handleCard)
	mux.HandleFunc("/.well-known/agent.json", s.handleCard)
	mux.HandleFunc("/", s.handleRPC)
	return mux, s, nil
}

// Handler builds the A2A HTTP handler for the workflows under dir — for
// embedding in another server or for tests. Serve is this plus an
// http.Server and signal handling.
func Handler(dir, baseURL string, logw io.Writer) (http.Handler, error) {
	h, _, err := build(dir, baseURL, logw)
	return h, err
}

// HandlerConfig is Handler with the hardening in cfg applied (bearer token,
// principal header, body cap).
func HandlerConfig(dir, baseURL string, cfg Config, logw io.Writer) (http.Handler, error) {
	h, _, err := buildConfig(dir, baseURL, cfg, logw)
	return h, err
}

type task struct {
	id       string
	skill    string
	owner    string // the principal that sent the message; see findTask
	state    string
	created  time.Time
	updated  time.Time
	result   *execsvc.Result
	errMsg   string
	cancel   context.CancelFunc
	done     chan struct{} // closed once the task reaches a terminal state
	doneOnce sync.Once
}

func (t *task) markDone() { t.doneOnce.Do(func() { close(t.done) }) }

func (s *server) handleCard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.agentCard())
}

func (s *server) agentCard() map[string]any {
	names := s.sortedNames()
	skills := make([]map[string]any, 0, len(names))
	for _, n := range names {
		wf := s.workflows[n]
		desc := wf.Pipeline.Description
		if desc == "" {
			desc = fmt.Sprintf("Runs the mhl %s %q.", wf.KindLabel(), n)
		}
		desc += " Pass inputs as message.metadata.input."
		// Non-standard hints: the JSON Schema of this skill's inputs and,
		// for a typed signature, of its result.
		meta := map[string]any{"inputSchema": wf.Pipeline.InputSchema()}
		if outSchema := wf.Pipeline.OutputSchema(); outSchema != nil {
			meta["outputSchema"] = outSchema
		}
		skills = append(skills, map[string]any{
			"id":          n,
			"name":        n,
			"description": desc,
			"tags":        []string{"mhl"},
			"inputModes":  []string{"application/json"},
			"outputModes": []string{"application/json"},
			"metadata":    meta,
		})
	}
	return map[string]any{
		"name":               "mhl",
		"description":        "mhl pipelines and workflows exposed as A2A skills.",
		"version":            ServerVersion,
		"protocolVersion":    protocolVersion,
		"url":                s.baseURL,
		"preferredTransport": "JSONRPC",
		"capabilities":       map[string]any{"streaming": false, "pushNotifications": false},
		"defaultInputModes":  []string{"application/json", "text/plain"},
		"defaultOutputModes": []string{"application/json"},
		"skills":             skills,
	}
}

func (s *server) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST JSON-RPC only", http.StatusMethodNotAllowed)
		return
	}
	principal, ok := s.guard.check(w, r)
	if !ok {
		return
	}
	var req rpcReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, rpcErrResp(nil, -32700, "parse error: "+err.Error()))
		return
	}
	switch req.Method {
	case "message/send":
		s.rpcMessageSend(w, r, req, principal)
	case "tasks/get":
		s.rpcTasksGet(w, req, principal)
	case "tasks/cancel":
		s.rpcTasksCancel(w, req, principal)
	default:
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32601, "method not found: "+req.Method))
	}
}

// rpcMessageSend starts a task for the named skill. principal is the caller
// identity the guard extracted from the trusted principal header ("" without
// one); the run sees it as `context.principal`, as under `serve mcp --http`.
func (s *server) rpcMessageSend(w http.ResponseWriter, r *http.Request, req rpcReq, principal string) {
	s.sweep()

	var p struct {
		Message struct {
			Metadata map[string]any `json:"metadata"`
		} `json:"message"`
		Metadata      map[string]any `json:"metadata"`
		Configuration struct {
			Blocking bool `json:"blocking"`
		} `json:"configuration"`
	}
	_ = json.Unmarshal(req.Params, &p)

	meta := p.Message.Metadata
	if meta == nil {
		meta = p.Metadata
	}
	skill, _ := meta["skill"].(string)
	if skill == "" {
		if len(s.workflows) == 1 {
			skill = s.sortedNames()[0]
		} else {
			writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32602,
				"message.metadata.skill is required; skills: "+joinNames(s.sortedNames())))
			return
		}
	}
	wf, ok := s.workflows[skill]
	if !ok {
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32602, fmt.Sprintf("unknown skill %q", skill)))
		return
	}
	inputs, _ := meta["input"].(map[string]any)
	// Enforce the skill's advertised inputSchema before a task exists: a
	// missing required input or an undeclared one is -32602 here, not a
	// task that fails on its first step.
	if err := wf.Pipeline.ValidateInputs(inputs); err != nil {
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32602, err.Error()))
		return
	}
	// A task cannot be resumed, so a stage's inputs — which a run would
	// otherwise pause to ask for on entering it — are required up front.
	var stageMissing []string
	for _, in := range wf.Pipeline.Inputs {
		if _, ok := inputs[in.Name]; !ok && in.Stage != "" && in.Required() {
			stageMissing = append(stageMissing, fmt.Sprintf("%q (stage %s)", in.Name, in.Stage))
		}
	}
	if len(stageMissing) > 0 {
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32602, fmt.Sprintf("invalid inputs for %q: an A2A task cannot be resumed, so stage inputs are required up front — missing %s", wf.Name, strings.Join(stageMissing, ", "))))
		return
	}

	// The task outlives this request, so its context is not r.Context(); it
	// only takes the caller's trace context (a traceparent header) from it.
	runCtx, cancel := context.WithCancel(telemetry.ExtractHTTP(context.Background(), r.Header))
	t := &task{
		id:      runtime.NewSessionID(),
		skill:   skill,
		owner:   principal,
		state:   "submitted",
		created: time.Now(),
		updated: time.Now(),
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	s.mu.Lock()
	if s.draining {
		s.mu.Unlock()
		cancel()
		writeJSON(w, http.StatusServiceUnavailable, rpcErrResp(req.ID, -32000, "server is draining — not accepting new tasks"))
		return
	}
	s.tasks[t.id] = t
	s.active++
	s.running.Add(1)
	s.mu.Unlock()

	go s.runTask(runCtx, t, wf, inputs, principal)

	// configuration.blocking: hold the response until the task reaches a
	// terminal state, bounded by blockingWait and the client's own
	// connection. Otherwise return the freshly-submitted Task to poll.
	if p.Configuration.Blocking {
		select {
		case <-t.done:
		case <-time.After(blockingWait):
		case <-r.Context().Done():
		}
	}

	writeJSON(w, http.StatusOK, rpcOK(req.ID, s.taskView(t)))
}

func (s *server) runTask(ctx context.Context, t *task, wf execsvc.Workflow, inputs map[string]any, principal string) {
	defer func() {
		t.cancel()
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
		s.running.Done()
	}()
	s.setState(t, "working", "")

	base, err := os.MkdirTemp("", "mhl-a2a-run-")
	if err != nil {
		s.finish(t, nil, "run dir: "+err.Error())
		return
	}
	defer os.RemoveAll(base)

	out := newTaskLog(&s.outMu, s.logw, t.skill, t.id)
	res, runErr := execsvc.Run(execsvc.Request{
		Context:   ctx,
		Program:   wf.Program,
		File:      wf.File,
		Workflow:  wf.Name,
		Inputs:    inputs,
		BaseDir:   base,
		Principal: principal,
		Out:       out,
		Digests:   wf.Digests,
	})
	out.Flush()
	if runErr != nil {
		if ctx.Err() != nil {
			s.setState(t, "canceled", runErr.Error())
			return
		}
		s.finish(t, nil, runErr.Error())
		return
	}
	s.finish(t, res, "")
}

func (s *server) setState(t *task, state, msg string) {
	s.mu.Lock()
	if t.state != "canceled" {
		t.state, t.errMsg, t.updated = state, msg, time.Now()
		if isTerminal(state) {
			s.outcomes[state]++
		}
	}
	terminal := isTerminal(t.state)
	s.mu.Unlock()
	if terminal {
		t.markDone()
	}
}

func (s *server) finish(t *task, res *execsvc.Result, errMsg string) {
	s.mu.Lock()
	if t.state != "canceled" {
		t.result, t.errMsg, t.updated = res, errMsg, time.Now()
		if errMsg != "" {
			t.state = "failed"
		} else {
			t.state = "completed"
		}
		s.outcomes[t.state]++
	}
	s.mu.Unlock()
	t.markDone()
}

func isTerminal(state string) bool {
	return state == "completed" || state == "failed" || state == "canceled" || state == "rejected"
}

// findTask returns the task id if principal sent the message that created it.
// Another caller's task reads exactly like an unknown one. Without a principal
// header every caller is "", so the shared token is the only boundary.
func (s *server) findTask(id, principal string) (*task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok || t.owner != principal {
		return nil, false
	}
	return t, true
}

func (s *server) rpcTasksGet(w http.ResponseWriter, req rpcReq, principal string) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(req.Params, &p)
	t, ok := s.findTask(p.ID, principal)
	if !ok {
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32001, fmt.Sprintf("task %q not found", p.ID)))
		return
	}
	writeJSON(w, http.StatusOK, rpcOK(req.ID, s.taskView(t)))
}

func (s *server) rpcTasksCancel(w http.ResponseWriter, req rpcReq, principal string) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(req.Params, &p)
	t, ok := s.findTask(p.ID, principal)
	if !ok {
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32001, fmt.Sprintf("task %q not found", p.ID)))
		return
	}

	s.mu.Lock()
	terminal := isTerminal(t.state)
	s.mu.Unlock()
	if terminal {
		// A2A TaskNotCancelableError.
		writeJSON(w, http.StatusOK, rpcErrResp(req.ID, -32002,
			fmt.Sprintf("task %q is already in terminal state %q", p.ID, t.state)))
		return
	}

	t.cancel()
	s.mu.Lock()
	if !isTerminal(t.state) {
		t.state, t.updated = "canceled", time.Now()
		s.outcomes["canceled"]++
	}
	s.mu.Unlock()
	t.markDone()
	writeJSON(w, http.StatusOK, rpcOK(req.ID, s.taskView(t)))
}

// taskView renders a task as the A2A Task object.
func (s *server) taskView(t *task) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()

	status := map[string]any{
		"state":     t.state,
		"timestamp": t.updated.UTC().Format(time.RFC3339),
	}
	if t.errMsg != "" {
		status["message"] = map[string]any{
			"role":  "agent",
			"parts": []map[string]any{{"kind": "text", "text": auth.Redact(t.errMsg)}},
		}
	}
	view := map[string]any{
		"id":        t.id,
		"contextId": t.id,
		"kind":      "task",
		"status":    status,
	}
	if t.state == "completed" && t.result != nil {
		// Redact resolved credentials before the result artifact leaves the
		// process (recurses into nested objects/arrays).
		data := runtime.RedactVars(t.result.Vars)
		if data == nil {
			data = map[string]any{}
		}
		text, _ := json.MarshalIndent(data, "", "  ")
		// The result twice: as JSON text, first (what a caller reading
		// parts[0].text has always found), then as a data part, the typed
		// form A2A has for the application/json the Agent Card advertises.
		view["artifacts"] = []map[string]any{{
			"artifactId": "result",
			"name":       "result",
			"parts": []map[string]any{
				{"kind": "text", "text": string(text)},
				{"kind": "data", "data": data},
			},
		}}
	}
	return view
}

func (s *server) sweep() {
	cut := time.Now().Add(-taskTTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.tasks {
		if t.updated.Before(cut) {
			delete(s.tasks, id)
		}
	}
}

func (s *server) sortedNames() []string {
	names := make([]string, 0, len(s.workflows))
	for n := range s.workflows {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func joinNames(n []string) string {
	out := ""
	for i, s := range n {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("A2A-Version", protocolVersion)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
