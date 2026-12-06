package nativeops_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/nativeops"
)

func TestExecCapturesOutputAndExitCode(t *testing.T) {
	result, err := nativeops.Exec(context.Background(), "echo hello", nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if result["exit_code"] != 0.0 {
		t.Errorf("exit_code = %v, want 0", result["exit_code"])
	}
	if !strings.Contains(result["stdout"].(string), "hello") {
		t.Errorf("stdout = %q", result["stdout"])
	}
}

// TestExecNonZeroExitIsNotAnError confirms cmd.exec's philosophy: a
// non-zero exit is a normal, inspectable outcome (result["exit_code"]),
// not a Go error — matching how an agent.run caller never sees a raw
// exec.ExitError either.
func TestExecNonZeroExitIsNotAnError(t *testing.T) {
	result, err := nativeops.Exec(context.Background(), "false", nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if result["exit_code"] == 0.0 {
		t.Errorf("exit_code = %v, want non-zero", result["exit_code"])
	}
}

func TestExecBadBinaryErrors(t *testing.T) {
	_, err := nativeops.Exec(context.Background(), "definitely-not-a-real-binary-xyz", nativeops.ExecOptions{})
	if err == nil {
		t.Fatal("expected an error for a binary that does not exist")
	}
}

func TestExecEmptyCommandErrors(t *testing.T) {
	_, err := nativeops.Exec(context.Background(), "   ", nativeops.ExecOptions{})
	if err == nil || !strings.Contains(err.Error(), "command must not be empty") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestExecTimeoutErrors(t *testing.T) {
	started := time.Now()
	_, err := nativeops.Exec(context.Background(), "sleep 30", nativeops.ExecOptions{Timeout: 20 * time.Millisecond})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("Exec took too long to return after timeout: %v", time.Since(started))
	}
}

// TestExecArgsPreservesSpacesInASingleArgument is the case Exec's
// whitespace-splitting cannot handle: a single argument (e.g. a git commit
// message) containing spaces must survive as one argv element.
func TestExecArgsPreservesSpacesInASingleArgument(t *testing.T) {
	result, err := nativeops.ExecArgs(context.Background(), []string{"echo", "-n", "hello world"}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecArgs: %v", err)
	}
	if result["stdout"] != "hello world" {
		t.Errorf("stdout = %q, want %q", result["stdout"], "hello world")
	}
	if result["exit_code"] != 0.0 {
		t.Errorf("exit_code = %v, want 0", result["exit_code"])
	}
}

func TestExecArgsNonZeroExitIsNotAnError(t *testing.T) {
	result, err := nativeops.ExecArgs(context.Background(), []string{"false"}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecArgs: %v", err)
	}
	if result["exit_code"] == 0.0 {
		t.Errorf("exit_code = %v, want non-zero", result["exit_code"])
	}
}

func TestExecArgsEmptyArgvErrors(t *testing.T) {
	_, err := nativeops.ExecArgs(context.Background(), nil, nativeops.ExecOptions{})
	if err == nil || !strings.Contains(err.Error(), "argv must not be empty") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestExecArgsTimeoutErrors(t *testing.T) {
	started := time.Now()
	_, err := nativeops.ExecArgs(context.Background(), []string{"sleep", "30"}, nativeops.ExecOptions{Timeout: 20 * time.Millisecond})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("ExecArgs took too long to return after timeout: %v", time.Since(started))
	}
}

// TestExecAllRunsCommandsConcurrently is the reason ExecAll exists over a
// sequential loop of ExecArgs calls: three 300ms sleeps must finish in
// well under 900ms (their sum) if they truly ran in parallel, not one
// after another.
func TestExecAllRunsCommandsConcurrently(t *testing.T) {
	started := time.Now()
	results, err := nativeops.ExecAll(context.Background(), [][]string{
		{"sleep", "0.3"},
		{"sleep", "0.3"},
		{"sleep", "0.3"},
	}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecAll: %v", err)
	}
	elapsed := time.Since(started)
	if elapsed > 800*time.Millisecond {
		t.Errorf("ExecAll took %v, expected the three sleeps to overlap (well under their 900ms sum)", elapsed)
	}
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	for i, r := range results {
		if r["exit_code"] != 0.0 {
			t.Errorf("results[%d].exit_code = %v, want 0", i, r["exit_code"])
		}
	}
}

// TestExecAllPreservesInputOrderNotCompletionOrder confirms results[i]
// always corresponds to commands[i], even when a later command finishes
// before an earlier one.
func TestExecAllPreservesInputOrderNotCompletionOrder(t *testing.T) {
	results, err := nativeops.ExecAll(context.Background(), [][]string{
		{"sh", "-c", "sleep 0.2; echo first"},
		{"echo", "second"},
	}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecAll: %v", err)
	}
	if !strings.Contains(results[0]["stdout"].(string), "first") {
		t.Errorf("results[0].stdout = %q, want it to contain %q", results[0]["stdout"], "first")
	}
	if !strings.Contains(results[1]["stdout"].(string), "second") {
		t.Errorf("results[1].stdout = %q, want it to contain %q", results[1]["stdout"], "second")
	}
}

func TestExecAllNonZeroExitIsNotAnError(t *testing.T) {
	results, err := nativeops.ExecAll(context.Background(), [][]string{
		{"true"},
		{"false"},
	}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecAll: %v", err)
	}
	if results[0]["exit_code"] != 0.0 {
		t.Errorf("results[0].exit_code = %v, want 0", results[0]["exit_code"])
	}
	if results[1]["exit_code"] == 0.0 {
		t.Errorf("results[1].exit_code = 0, want non-zero")
	}
}

func TestExecAllBadBinaryAbortsTheWholeBatch(t *testing.T) {
	_, err := nativeops.ExecAll(context.Background(), [][]string{
		{"echo", "ok"},
		{"definitely-not-a-real-binary-xyz"},
	}, nativeops.ExecOptions{})
	if err == nil {
		t.Fatal("expected an error for a binary that does not exist")
	}
	if !strings.Contains(err.Error(), "cmd.exec_all[1]") {
		t.Errorf("expected the error to identify the failing index, got: %v", err)
	}
}

func TestExecAllEmptyCommandsReturnsEmptyResults(t *testing.T) {
	results, err := nativeops.ExecAll(context.Background(), nil, nativeops.ExecOptions{})
	if err != nil {
		t.Fatalf("ExecAll: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("got %d results, want 0", len(results))
	}
}

func TestResolveDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := nativeops.ResolveDir(""); err != nil || got != "" {
		t.Errorf(`ResolveDir("") = %q, %v; want "", nil`, got, err)
	}
	if got, err := nativeops.ResolveDir("."); err != nil || !filepath.IsAbs(got) {
		t.Errorf(`ResolveDir(".") = %q, %v; want an absolute path`, got, err)
	}
	if _, err := nativeops.ResolveDir(filepath.Join(dir, "missing")); err == nil || !strings.Contains(err.Error(), "cwd not found") {
		t.Errorf("missing dir: err = %v", err)
	}
	if _, err := nativeops.ResolveDir(file); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("file: err = %v", err)
	}
}

func TestExecArgsRunsInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := nativeops.ExecArgs(context.Background(), []string{"ls"}, nativeops.ExecOptions{Dir: dir})
	if err != nil {
		t.Fatalf("ExecArgs: %v", err)
	}
	if !strings.Contains(result["stdout"].(string), "marker.txt") {
		t.Errorf("stdout = %q, want marker.txt listed", result["stdout"])
	}
}

// With TimeoutResult a command that outlives its timeout becomes a result
// (timed_out, exit_code -1, output so far) and the other commands' results
// survive, in input order.
func TestExecAllTimeoutResultKeepsEveryItem(t *testing.T) {
	started := time.Now()
	results, err := nativeops.ExecAll(context.Background(), [][]string{
		{"sh", "-c", "echo rapido"},
		{"sh", "-c", "echo antes; sleep 30; echo lento"},
		{"sh", "-c", "exit 4"},
	}, nativeops.ExecOptions{Timeout: 300 * time.Millisecond, TimeoutResult: true})
	if err != nil {
		t.Fatalf("ExecAll: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("ExecAll took %v: the timed-out command was not killed", elapsed)
	}
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	if r := results[0]; r["stdout"] != "rapido\n" || r["exit_code"] != 0.0 || r["timed_out"] != false {
		t.Errorf("results[0] = %v, want rapido / exit 0 / timed_out false", r)
	}
	if r := results[1]; r["timed_out"] != true || r["exit_code"] != -1.0 || r["stdout"] != "antes\n" {
		t.Errorf("results[1] = %v, want timed_out true / exit -1 / the output before the kill", r)
	}
	if r := results[2]; r["exit_code"] != 4.0 || r["timed_out"] != false {
		t.Errorf("results[2] = %v, want exit 4 / timed_out false", r)
	}
}

// Without TimeoutResult the timeout still aborts the batch, and no result
// carries timed_out.
func TestExecAllTimeoutWithoutOptionAborts(t *testing.T) {
	_, err := nativeops.ExecAll(context.Background(), [][]string{
		{"echo", "ok"},
		{"sleep", "30"},
	}, nativeops.ExecOptions{Timeout: 100 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "cmd.exec_all[1]") {
		t.Fatalf("err = %v, want the timeout of item 1", err)
	}

	results, err := nativeops.ExecAll(context.Background(), [][]string{{"echo", "ok"}}, nativeops.ExecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := results[0]["timed_out"]; ok {
		t.Errorf("results[0] = %v: timed_out only appears with TimeoutResult", results[0])
	}
}

// TimeoutResult covers only the command's own deadline: the caller's
// context ending (run cancel, step timeout) still raises.
func TestExecTimeoutResultParentCancelStillRaises(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := nativeops.ExecArgs(ctx, []string{"sleep", "30"}, nativeops.ExecOptions{Timeout: 10 * time.Second, TimeoutResult: true})
	if err == nil {
		t.Fatal("expected the parent context's deadline to raise")
	}

	r, err := nativeops.Exec(context.Background(), "sleep 30", nativeops.ExecOptions{Timeout: 100 * time.Millisecond, TimeoutResult: true})
	if err != nil || r["timed_out"] != true {
		t.Fatalf("cmd.exec own timeout: r = %v, err = %v, want timed_out true", r, err)
	}
}
