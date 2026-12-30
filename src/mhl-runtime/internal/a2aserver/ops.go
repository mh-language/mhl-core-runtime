package a2aserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Operational endpoints for running under an orchestrator, the same three
// `mhl serve mcp --http` has. They are unauthenticated, since a kubelet probe
// carries no bearer token, and expose no workflow data.
const (
	healthzPath = "/healthz"
	readyzPath  = "/readyz"
	metricsPath = "/metrics"
)

// cancelGrace bounds how long shutdown waits for canceled tasks to unwind,
// so their subprocesses are stopped rather than orphaned.
const cancelGrace = 5 * time.Second

func (s *server) registerOps(mux *http.ServeMux) {
	mux.HandleFunc(healthzPath, getOnly(func(w http.ResponseWriter) {
		// Liveness does not flip during a drain: a draining pod must not be
		// restarted out from under its tasks.
		_, _ = io.WriteString(w, "ok\n")
	}))
	mux.HandleFunc(readyzPath, getOnly(func(w http.ResponseWriter) {
		s.mu.Lock()
		draining := s.draining
		s.mu.Unlock()
		if draining {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "draining\n")
			return
		}
		_, _ = io.WriteString(w, "ready\n")
	}))
	mux.HandleFunc(metricsPath, getOnly(func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		s.renderMetrics(w)
	}))
}

func getOnly(serve func(http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		serve(w)
	}
}

// renderMetrics writes the Prometheus text exposition.
func (s *server) renderMetrics(w io.Writer) {
	s.mu.Lock()
	active := s.active
	completed, failed, canceled := s.outcomes["completed"], s.outcomes["failed"], s.outcomes["canceled"]
	s.mu.Unlock()

	fmt.Fprint(w, "# HELP mhl_serve_a2a_tasks_total A2A tasks by terminal outcome.\n")
	fmt.Fprint(w, "# TYPE mhl_serve_a2a_tasks_total counter\n")
	fmt.Fprintf(w, "mhl_serve_a2a_tasks_total{outcome=\"completed\"} %d\n", completed)
	fmt.Fprintf(w, "mhl_serve_a2a_tasks_total{outcome=\"failed\"} %d\n", failed)
	fmt.Fprintf(w, "mhl_serve_a2a_tasks_total{outcome=\"canceled\"} %d\n", canceled)
	fmt.Fprint(w, "# HELP mhl_serve_a2a_tasks_active A2A tasks currently executing.\n")
	fmt.Fprint(w, "# TYPE mhl_serve_a2a_tasks_active gauge\n")
	fmt.Fprintf(w, "mhl_serve_a2a_tasks_active %d\n", active)
}

// drain refuses new tasks, waits up to timeout for the running ones, then
// cancels what is left and gives it cancelGrace to unwind. tasks/get keeps
// answering meanwhile, so a caller can still collect a result.
func (s *server) drain(timeout time.Duration) {
	s.mu.Lock()
	s.draining = true
	active := s.active
	s.mu.Unlock()
	s.logf("mhl serve a2a: draining, %d task(s) running, timeout %s\n", active, timeout)

	// No task starts once draining is set, so the count only falls.
	idle := make(chan struct{})
	go func() { s.running.Wait(); close(idle) }()

	if timeout > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		select {
		case <-idle:
			return
		case <-ctx.Done():
		}
	}

	s.mu.Lock()
	active = s.active
	for _, t := range s.tasks {
		t.cancel()
	}
	s.mu.Unlock()
	if active > 0 {
		s.logf("mhl serve a2a: canceling %d task(s)\n", active)
	}
	select {
	case <-idle:
	case <-time.After(cancelGrace):
	}
}

// logf writes a server line without splitting a task's.
func (s *server) logf(format string, args ...any) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	fmt.Fprintf(s.logw, format, args...)
}

// checkPublicURL validates Config.PublicURL: clients connect to it, so it
// must be an absolute http(s) URL.
func checkPublicURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("public URL %q: want an absolute http(s) URL, e.g. https://agents.example.com/", raw)
	}
	return nil
}
