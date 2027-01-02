// Package cli implements the mhl command-line surface: argument parsing and
// dispatch for `mhl run`, `mhl test`, and `mhl lint`. It parses a .mh file
// with internal/lang/parser, then hands the resulting AST to
// internal/engine/interpreter (for `run`/`test`) or internal/lang/lint (for
// `lint`) to do the actual work — this package owns none of the language
// evaluation itself.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/a2aserver"
	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/features/memory"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
	"github.com/mh-language/mhl-core-runtime/internal/lang/mhfile"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
	"github.com/mh-language/mhl-core-runtime/internal/lsp"
	"github.com/mh-language/mhl-core-runtime/internal/mcpserver"
	"github.com/mh-language/mhl-core-runtime/internal/scaffold"
)

// Version is the mhl CLI's version string, reported by `mhl version` (and
// the `--version`/`-v` aliases). It defaults to "dev" for a plain `go
// build`; the Makefile's `build`/`release` targets inject the real value at
// link time via `-ldflags -X`, derived from `git describe` — so a binary
// built outside that Makefile (or without a tag reachable from HEAD) always
// says "dev" rather than a stale or fabricated version number.
var Version = "dev"

// The packages below this one in the dependency order can't read Version
// themselves, so hand it over: the host version an external extension's
// handshake sees, and the servers' and checkpoints' own.
func init() {
	external.SetHostVersion(Version)
	mcpserver.ServerVersion = Version
	a2aserver.ServerVersion = Version
	runtime.Version = Version
}

// Run dispatches a mhl subcommand. It writes user-facing output to out and
// returns a non-nil error on failure.
func Run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: mhl <command> [args]\n  commands: init, new, run, test, eval, lint, graph, lsp, serve, pack, extension, cron, version, help\n  run `mhl help` for details")
	}
	switch args[0] {
	case "help", "-h", "--help":
		return printHelp(out)
	}
	// `mhl <command> ... -h|--help` prints that command's focused usage
	// instead of running it.
	if wantsHelp(args[1:]) {
		return printCommandHelp(out, helpPath(args))
	}
	switch args[0] {
	case "init":
		return runInit(args[1:], out)
	case "new":
		return runNew(args[1:], out)
	case "run":
		return runPipeline(args[1:], out)
	case "test":
		return runTests(args[1:], out)
	case "eval":
		return runEvals(args[1:], out)
	case "lint":
		return runLint(args[1:], out)
	case "graph":
		return runGraph(args[1:], out)
	case "lsp":
		return runLSP(out)
	case "serve":
		return runServe(args[1:], out)
	case "pack":
		return runPack(args[1:], out)
	case "extension":
		return runExtension(args[1:], out)
	case "cron":
		return runCron(args[1:], out)
	case "version", "--version", "-v":
		fmt.Fprintln(out, "mhl", Version)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// runLSP implements:
//
//	mhl lsp
//
// It starts a Language Server Protocol server on stdin/stdout for editor
// integrations (see mhl-vscode). out must be exactly the client's stdin —
// unlike every other subcommand, nothing but LSP-framed JSON-RPC may ever
// be written to it, so this stays the one command that treats out as a raw
// protocol stream rather than as user-facing text.
func runLSP(out io.Writer) error {
	return lsp.Serve(os.Stdin, out)
}

// runPipeline implements:
//
//	mhl run <pipeline.mh> [--workflow <name>] [--input key=value ...] [--resume [--force]] [--session <id>] [--format text|json|jsonl] [--dry-run] [--no-cache] [--env-file <path> ...]
//
// It executes a pipeline from the start, or resumes it from the last saved
// checkpoint when --resume is given (IF-1). --resume refuses a checkpoint
// written for a structurally different version of the pipeline; --force
// downgrades that to a warning. --format json writes one machine-readable
// object (result on success, a typed error with kind/step/hint on failure)
// and captures the run's own output into its `log` field. --format jsonl
// streams one event per line instead (run_events.go) — run_start,
// step_start/step_end, log, and a final result — for a caller following the
// run live. SIGINT/SIGTERM cancel the run at the next step boundary (a
// blocking call in flight is aborted too), saving the resume checkpoint,
// instead of killing the process; a second signal kills it. --workflow picks
// which declared pipeline/workflow to run (default: the first entry point in
// the file). --dry-run validates
// the file (parse, imports, lint, input contract) and prints the static plan
// — step order, parallel groups, checkpoint policy — without executing any
// step or calling any agent. Before anything runs, the working directory's
// `.env` (or each --env-file instead) is loaded into the environment
// (envfile.go); a variable already set wins.
func runPipeline(args []string, out io.Writer) error {
	args, envFiles, err := takeEnvFiles(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: mhl run <pipeline.mh> [--workflow <name>] [--input key=value ...] [--resume [--force] [--decision <json> | --from <stage>]] [--format text|json|jsonl] [--dry-run] [--no-cache] [--env-file <path> ...]")
	}
	if err := loadEnvFiles(envFiles); err != nil {
		return err
	}
	defer loadSessionExtensions(out)()
	file := args[0]
	resume := false
	force := false
	dryRun := false
	noCache := false
	format := "text"
	sessionFlag := ""
	workflow := ""
	stateDir := "."
	var decision any
	from := ""
	inputs := map[string]any{}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--resume":
			resume = true
		case "--force":
			force = true
		case "--dry-run":
			dryRun = true
		case "--no-cache":
			noCache = true
		case "--format":
			if i+1 >= len(args) {
				return fmt.Errorf("--format requires a value (text|json|jsonl)")
			}
			i++
			format = args[i]
			if format != "text" && format != "json" && format != "jsonl" {
				return fmt.Errorf("--format must be text, json or jsonl, got %q", format)
			}
		case "--workflow":
			if i+1 >= len(args) {
				return fmt.Errorf("--workflow requires a pipeline/workflow name")
			}
			i++
			workflow = args[i]
		case "--state-dir":
			if i+1 >= len(args) || args[i+1] == "" {
				return fmt.Errorf("--state-dir requires a directory")
			}
			i++
			stateDir = args[i]
		case "--session":
			if i+1 >= len(args) {
				return fmt.Errorf("--session requires an id argument")
			}
			i++
			sessionFlag = args[i]
		case "--decision":
			if i+1 >= len(args) {
				return fmt.Errorf("--decision requires a value: JSON (`{\"action\": \"Approve\"}`, `true`) or a bare string")
			}
			i++
			// JSON when it parses (an object, a number, a bool, a quoted
			// string), else the text itself — `--decision Approve` for an
			// enum or string decision.
			if err := json.Unmarshal([]byte(args[i]), &decision); err != nil {
				decision = args[i]
			}
		case "--from":
			if i+1 >= len(args) {
				return fmt.Errorf("--from requires a stage name")
			}
			i++
			from = args[i]
		case "--input":
			if i+1 >= len(args) {
				return fmt.Errorf("--input requires a key=value argument")
			}
			i++
			k, v, ok := strings.Cut(args[i], "=")
			if !ok {
				return fmt.Errorf("--input expects key=value, got %q", args[i])
			}
			inputs[k] = v
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}

	if force && !resume {
		return fmt.Errorf("--force only applies with --resume")
	}
	if decision != nil && !resume {
		return fmt.Errorf("--decision only applies with --resume (it answers the gate a paused run waits at)")
	}
	if from != "" && !resume {
		return fmt.Errorf("--from only applies with --resume (it redoes a stage of a stopped run)")
	}
	if dryRun {
		if resume {
			return fmt.Errorf("--dry-run cannot be combined with --resume")
		}
		if format == "jsonl" {
			return fmt.Errorf("--dry-run cannot be combined with --format jsonl (use --format json)")
		}
		return dryRunPipeline(out, file, workflow, inputs, format)
	}

	// In json mode the run's own progress / log() output is captured instead
	// of printed, so stdout carries exactly one JSON object.
	runOut := out
	var jsonLog bytes.Buffer
	if format == "json" {
		runOut = &jsonLog
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		// After the first signal, restore default handling so a second one
		// kills a run that is slow to reach its cancellation point.
		<-ctx.Done()
		stop()
	}()

	// Stderr, not out: --format json/jsonl keep stdout to their own records.
	defer startTelemetry(os.Stderr)()
	// A TRACEPARENT from whoever started this process makes the run a child
	// of that caller's span.
	runCtx := telemetry.ExtractEnv(ctx, os.Getenv)

	req := execsvc.Request{
		Context:     runCtx,
		Source:      file,
		Workflow:    workflow,
		Inputs:      inputs,
		BaseDir:     stateDir, // the root of the run's .mhl/state
		Session:     sessionFlag,
		Resume:      resume,
		ForceResume: force,
		NoCache:     noCache,
		Decision:    decision,
		From:        from,
		Out:         runOut,
	}
	var events *eventWriter
	if format == "jsonl" {
		events = newEventWriter(out)
		events.hook(&req)
	}
	res, err := execsvc.Run(req)

	if events != nil {
		events.result(res, err, file)
		return err
	}
	if format == "json" {
		writeRunJSON(out, res, err, file, jsonLog.String())
		return err
	}

	if err != nil {
		return err
	}

	if !res.Loop {
		if res.Resumed && from != "" {
			fmt.Fprintf(out, "resumed pipeline %q at stage %q; skipped %d completed step(s)\n", res.PipelineName, from, len(res.Skipped))
		} else if res.Resumed {
			fmt.Fprintf(out, "resumed pipeline %q; skipped %d completed step(s)\n", res.PipelineName, len(res.Skipped))
		}
		fmt.Fprintf(out, "executed %d step(s)\n", len(res.Executed))
		if res.Broke {
			printBreakReason(out, res.PipelineName, res.BreakReason)
		}
		if res.Paused {
			printPauseReason(out, res.PipelineName, res.PauseReason)
			printAwaiting(out, res.Awaiting)
			printAwaitingInputs(out, res.AwaitingInputs)
		}
		return nil
	}

	if res.Resumed {
		fmt.Fprintf(out, "resumed loop %q at iteration %d\n", res.PipelineName, res.Iterations)
	}
	fmt.Fprintf(out, "loop %q ran %d iteration(s), stopped: %s\n", res.PipelineName, res.Iterations, res.TerminalReason)
	if res.TerminalReason == "break" {
		printBreakReason(out, res.PipelineName, res.BreakReason)
	}
	if res.TerminalReason == "pause" {
		printPauseReason(out, res.PipelineName, res.PauseReason)
	}
	return nil
}

func printBreakReason(out io.Writer, name string, reason any) {
	if reason != nil {
		fmt.Fprintf(out, "%q stopped by break: %v\n", name, runtime.RedactValue(reason))
	} else {
		fmt.Fprintf(out, "%q stopped by break\n", name)
	}
}

// printAwaiting tells how to answer the gate a paused run waits at.
func printAwaiting(out io.Writer, a *execsvc.Awaiting) {
	if a == nil {
		return
	}
	fmt.Fprintf(out, "awaiting a decision of type %s at %q: resume with --resume --decision '<json>'\n", a.Type, a.Step)
	if a.Name != "" || a.Description != "" {
		fmt.Fprintf(out, "decision: %s\n", strings.TrimPrefix(strings.TrimSuffix(a.Name+" — "+a.Description, " — "), " — "))
	}
	if a.Schema != nil {
		if b, err := json.Marshal(a.Schema); err == nil {
			fmt.Fprintf(out, "decision schema: %s\n", b)
		}
	}
}

// printAwaitingInputs tells which stage inputs a paused run waits for.
func printAwaitingInputs(out io.Writer, a *execsvc.AwaitingInputs) {
	if a == nil {
		return
	}
	flags := make([]string, len(a.Inputs))
	for i, name := range a.Inputs {
		flags[i] = "--input " + name + "=<value>"
	}
	fmt.Fprintf(out, "awaiting inputs for stage %q: %s — resume with --resume %s\n", a.Stage, strings.Join(a.Inputs, ", "), strings.Join(flags, " "))
}

func printPauseReason(out io.Writer, name string, reason any) {
	if reason != nil {
		fmt.Fprintf(out, "%q paused (resume with --resume): %v\n", name, runtime.RedactValue(reason))
	} else {
		fmt.Fprintf(out, "%q paused (resume with --resume)\n", name)
	}
}

// runTests implements:
//
//	mhl test <file.mh> [--env-file <path> ...]
//	mhl test <dir> [--env-file <path> ...]
//
// Like `mhl run`, it first loads the working directory's `.env` (or each
// --env-file instead) into the environment (envfile.go).
//
// Given a file, it runs every `test { ... }` block declared in it. Given a
// directory, it recursively finds every .mh file under it (same traversal
// as `mhl lint`) and runs the test blocks declared in each of them, in
// sorted order, aggregating one summary across all of them; files with no
// test blocks are skipped rather than treated as an error, since not every
// .mh file under a directory is expected to declare tests.
//
// Each describe block's assertion results are printed PASS/FAIL/SKIP per
// assertion (with a colored ✓/✗/○ glance-icon when out is a real terminal —
// see isTerminalWriter), followed by a per-describe subtotal, and finally
// an elaborate report across every suite (printTestReport, test_report.go):
// a one-line-per-suite breakdown, aggregate counts, an enumerated list of
// every failure's file/test/describe address, and a pass/fail banner. It
// returns a non-nil error (and so a non-zero exit code from cmd/mhl) when
// any assertion failed, or when no test blocks were found at all; an
// `incomplete(...)` assertion does not count as a failure.
func runTests(args []string, out io.Writer) error {
	args, envFiles, err := takeEnvFiles(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: mhl test <file.mh|dir> [--env-file <path> ...]")
	}
	if err := loadEnvFiles(envFiles); err != nil {
		return err
	}
	defer loadSessionExtensions(out)()
	target := args[0]
	start := time.Now()

	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("reading %s: %w", target, err)
	}

	var files []string
	if info.IsDir() {
		files, err = findMHLFiles(target)
		if err != nil {
			return err
		}
	} else {
		files = []string{target}
	}

	style := testReportStyle{color: isTerminalWriter(out)}
	var fileReports []fileReport
	var failures []testFailure
	anyFailed := false
	for _, file := range files {
		results, err := runTestFile(file, out)
		if err != nil {
			return err
		}
		if len(results) == 0 {
			continue
		}
		fileReports = append(fileReports, fileReport{file: file, results: results})

		for _, r := range results {
			fmt.Fprintf(out, "test %s\n", r.Name)
			for _, d := range r.Describes {
				fmt.Fprintf(out, "  describe %s\n", d.Name)
				dPassed, dFailed, dSkipped := 0, 0, 0
				for _, a := range d.Assertions {
					switch {
					case a.Skipped:
						dSkipped++
						fmt.Fprintf(out, "    %s %s\n", style.yellow("○ SKIP"), a.Detail)
					case a.Passed:
						dPassed++
						fmt.Fprintf(out, "    %s %s\n", style.green("✓ PASS"), a.Call)
					default:
						dFailed++
						fmt.Fprintf(out, "    %s %s — %s\n", style.red("✗ FAIL"), a.Call, a.Detail)
						failures = append(failures, testFailure{file: file, test: r.Name, describe: d.Name, call: a.Call, detail: a.Detail})
					}
				}
				fmt.Fprintf(out, "  %s %d passed, %d failed, %d incomplete\n", style.statusIcon(dFailed), dPassed, dFailed, dSkipped)
			}
			if r.Failed() {
				anyFailed = true
			}
		}
	}

	if len(fileReports) == 0 {
		return fmt.Errorf("no test blocks declared in %s", target)
	}

	printTestReport(out, style, fileReports, failures, len(files), time.Since(start))
	if anyFailed {
		return fmt.Errorf("%d assertion(s) failed", len(failures))
	}
	return nil
}

// runTestFile parses file and runs its declared test blocks, returning the
// raw per-test results for the caller to print and aggregate.
func runTestFile(file string, out io.Writer) ([]*interpreter.TestResult, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	prog, err := parser.ParseCached(file, string(src))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	if err := interpreter.ResolveImports(file, prog); err != nil {
		return nil, err
	}

	store := memory.NewKVStore()
	jsonStore := memory.NewJSONStore()
	return interpreter.RunTests(prog, file, out, store, jsonStore)
}

// runInit implements:
//
//	mhl init [dir]
//
// It scaffolds a new project in dir (default "."): an immediately-runnable
// main.mh, mhlproj.json recording this binary's version, the mhl agent skills
// under .mhl/skills, an AGENTS.md pointing an AI agent at them, and a
// .gitignore for run state (internal/scaffold). It never overwrites a file —
// fail closed, the same stance the rest of this package takes toward anything
// that could destroy a user's existing work: an existing main.mh or
// mhlproj.json aborts before anything is written, any other existing file is
// skipped and reported.
func runInit(args []string, out io.Writer) error {
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	report, err := scaffold.Write(dir, Version)
	if err != nil {
		return err
	}
	for _, p := range report.Created {
		fmt.Fprintf(out, "created %s\n", filepath.Join(dir, p))
	}
	if len(report.Skills) > 0 {
		fmt.Fprintf(out, "created %s: %s\n", filepath.Join(dir, filepath.FromSlash(scaffold.SkillsDir)), strings.Join(report.Skills, ", "))
	}
	for _, p := range report.Skipped {
		fmt.Fprintf(out, "skipped %s (already exists)\n", filepath.Join(dir, p))
	}
	entry := filepath.Join(dir, scaffold.MainFile)
	fmt.Fprintln(out, "next steps:")
	fmt.Fprintf(out, "  mhl run %s --input name=World\n", entry)
	fmt.Fprintf(out, "  mhl test %s\n", entry)
	fmt.Fprintf(out, "  mhl lint %s\n", dir)
	return nil
}

// runLint implements:
//
//	mhl lint [--fix [--dry-run]] [dir]
//
// With --fix it first rewrites the deprecated spellings of those files in
// place (lintFix). It recursively scans dir (defaulting to ".") for .mh files and statically
// reports every problem that would otherwise only surface when `mhl run`
// happens to reach the offending code (broken import/use, undeclared agent,
// misconfigured agent, syntax error), each with a file and line number.
func runLint(args []string, out io.Writer) error {
	dir := "."
	fix, dryRun, haveDir := false, false, false
	for _, a := range args {
		switch {
		case a == "--fix":
			fix = true
		case a == "--dry-run":
			dryRun = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("lint: unknown flag %s (see `mhl help lint`)", a)
		case haveDir:
			return fmt.Errorf("lint takes one directory, got %q and %q", dir, a)
		default:
			dir, haveDir = a, true
		}
	}
	if dryRun && !fix {
		return fmt.Errorf("lint: --dry-run goes with --fix")
	}
	if fix {
		if err := lintFix(dir, dryRun, out); err != nil {
			return err
		}
	}
	findings, err := lint.Dir(dir)
	if err != nil {
		return err
	}
	errs, warns := 0, 0
	for _, f := range findings {
		fmt.Fprintln(out, f.String())
		if f.IsWarning() {
			warns++
		} else {
			errs++
		}
	}
	// Only errors fail the command; a warning is advice.
	if errs > 0 {
		msg := fmt.Sprintf("%d problem(s) found", errs)
		if warns > 0 {
			msg += fmt.Sprintf(" (and %d warning(s))", warns)
		}
		fmt.Fprintln(out, msg)
		return fmt.Errorf("%s", msg)
	}
	if warns > 0 {
		fmt.Fprintf(out, "No problems found; %d warning(s).\n", warns)
		return nil
	}
	fmt.Fprintln(out, "No problems found.")
	return nil
}

// findMHLFiles returns the sorted list of .mh files under dir (recursively).
func findMHLFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && mhfile.Is(path) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}
