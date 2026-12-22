package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

const evalUsage = "usage: mhl eval <file.mh|dir> [--eval <name> ...] [--repeat N] [--concurrency N] [--cache] [--baseline <report.json>] [--tolerance X] [-o <report.json>] [--format text|json] [--verbose] [--env-file <path> ...]"

// evalReportVersion is the version of the report's JSON shape.
const evalReportVersion = 1

// evalReport is what `mhl eval -o` writes and `--format json` prints, and
// what `--baseline` reads back.
type evalReport struct {
	Version int              `json:"version"`
	OK      bool             `json:"ok"`
	MS      int64            `json:"ms"`
	Evals   []evalReportItem `json:"evals"`
}

type evalReportItem struct {
	Name     string                     `json:"name"`
	File     string                     `json:"file"`
	Workflow string                     `json:"workflow"`
	Cases    int                        `json:"cases"`
	Repeat   int                        `json:"repeat"`
	MS       int64                      `json:"ms"`
	OK       bool                       `json:"ok"`
	Scorers  []string                   `json:"scorers"`
	Scores   map[string]evalReportScore `json:"scores"`
	Results  []evalReportCase           `json:"results"`
}

type evalReportScore struct {
	Mean float64 `json:"mean"`
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	// Variation is the mean, over cases, of the standard deviation of a
	// case's repeats (interpreter.EvalScoreSummary).
	Variation float64 `json:"variation"`
	Errors    int     `json:"errors"`
	// Threshold is the declared lowest mean, Baseline the mean a
	// --baseline report recorded; Delta is Mean - Baseline.
	Threshold *float64 `json:"threshold,omitempty"`
	Baseline  *float64 `json:"baseline,omitempty"`
	Delta     *float64 `json:"delta,omitempty"`
	// BelowThreshold and Regressed are why the scorer failed the eval.
	BelowThreshold bool `json:"below_threshold,omitempty"`
	Regressed      bool `json:"regressed,omitempty"`
}

type evalReportCase struct {
	ID   string          `json:"id"`
	Runs []evalReportRun `json:"runs"`
}

type evalReportRun struct {
	Repeat int                `json:"repeat"`
	State  string             `json:"state"`
	Error  string             `json:"error,omitempty"`
	MS     int64              `json:"ms"`
	Scores map[string]float64 `json:"scores"`
	// Errors says why a scorer scored 0 without deciding.
	Errors map[string]string `json:"errors,omitempty"`
}

type evalFlags struct {
	target      string
	only        []string
	repeat      int
	concurrency int
	cache       bool
	baseline    string
	tolerance   float64
	output      string
	format      string
	verbose     bool
}

func parseEvalFlags(args []string) (evalFlags, error) {
	f := evalFlags{format: "text"}
	value := func(i int, name string) (string, error) {
		if i+1 >= len(args) || args[i+1] == "" {
			return "", fmt.Errorf("%s requires a value", name)
		}
		return args[i+1], nil
	}
	positive := func(i int, name string) (int, error) {
		v, err := value(i, name)
		if err != nil {
			return 0, err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, fmt.Errorf("%s must be a positive integer, got %q", name, v)
		}
		return n, nil
	}
	for i := 0; i < len(args); i++ {
		var err error
		switch a := args[i]; a {
		case "--eval":
			var v string
			if v, err = value(i, a); err == nil {
				f.only = append(f.only, v)
				i++
			}
		case "--repeat":
			if f.repeat, err = positive(i, a); err == nil {
				i++
			}
		case "--concurrency":
			if f.concurrency, err = positive(i, a); err == nil {
				i++
			}
		case "--cache":
			f.cache = true
		case "--verbose", "-v":
			f.verbose = true
		case "--baseline":
			if f.baseline, err = value(i, a); err == nil {
				i++
			}
		case "--tolerance":
			var v string
			if v, err = value(i, a); err == nil {
				f.tolerance, err = strconv.ParseFloat(v, 64)
				if err != nil || f.tolerance < 0 || f.tolerance > 1 {
					err = fmt.Errorf("--tolerance must be a number from 0 to 1, got %q", v)
				}
				i++
			}
		case "-o", "--output":
			if f.output, err = value(i, a); err == nil {
				i++
			}
		case "--format":
			if f.format, err = value(i, a); err == nil {
				if f.format != "text" && f.format != "json" {
					err = fmt.Errorf("--format must be text or json, got %q", f.format)
				}
				i++
			}
		default:
			if strings.HasPrefix(a, "-") || f.target != "" {
				return f, fmt.Errorf("unknown flag %q\n%s", a, evalUsage)
			}
			f.target = a
		}
		if err != nil {
			return f, err
		}
	}
	if f.target == "" {
		return f, errors.New(evalUsage)
	}
	if f.tolerance > 0 && f.baseline == "" {
		return f, errors.New("--tolerance only applies with --baseline")
	}
	return f, nil
}

// runEvals implements:
//
//	mhl eval <file.mh|dir> [flags]
//
// It runs every `eval` declared in the file (or in each .mh file under the
// directory), prints each eval's scores — each scorer's mean, and how much
// a case's repeats disagree, against its threshold and the --baseline
// report's mean — and
// returns an error (a non-zero exit) when an eval falls below a threshold,
// regresses past --tolerance, or cannot run. Agent replies are not taken
// from `cache:` unless --cache is given, so repeats measure variation.
func runEvals(args []string, out io.Writer) error {
	args, envFiles, err := takeEnvFiles(args)
	if err != nil {
		return err
	}
	f, err := parseEvalFlags(args)
	if err != nil {
		return err
	}
	if err := loadEnvFiles(envFiles); err != nil {
		return err
	}
	var baseline map[string]map[string]float64
	if f.baseline != "" {
		if baseline, err = readEvalBaseline(f.baseline); err != nil {
			return err
		}
	}
	info, err := os.Stat(f.target)
	if err != nil {
		return fmt.Errorf("reading %s: %w", f.target, err)
	}
	files := []string{f.target}
	if info.IsDir() {
		if files, err = findMHLFiles(f.target); err != nil {
			return err
		}
	}
	defer loadSessionExtensions(out)()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		// After the first signal, restore default handling so a second one
		// kills an eval that is slow to reach its cancellation point.
		<-ctx.Done()
		stop()
	}()
	defer startTelemetry(os.Stderr)()
	// A new variable, not ctx: the goroutine above still reads ctx.
	runCtx := telemetry.ExtractEnv(ctx, os.Getenv)

	start := time.Now()
	report := evalReport{Version: evalReportVersion, OK: true, Evals: []evalReportItem{}}
	text := f.format == "text"
	opts := interpreter.EvalOptions{Repeat: f.repeat, Concurrency: f.concurrency, Cache: f.cache, Only: f.only}
	if f.verbose {
		opts.Out = &redactingWriter{w: out}
		if !text {
			opts.Out = &redactingWriter{w: os.Stderr}
		}
	}
	var runErr error
	for _, file := range files {
		prog, err := parseEvalFile(file)
		if err != nil {
			return err
		}
		if !interpreter.HasEvals(prog) {
			continue
		}
		results, err := interpreter.RunEvals(runCtx, prog, file, opts)
		for _, res := range results {
			item := evalItem(file, res, baseline, f.tolerance)
			report.Evals = append(report.Evals, item)
			report.OK = report.OK && item.OK
			if text {
				printEvalItem(out, item)
			}
		}
		if err != nil {
			runErr = fmt.Errorf("%s: %w", file, err)
			report.OK = false
			break
		}
	}
	report.MS = time.Since(start).Milliseconds()
	if len(report.Evals) == 0 && runErr == nil {
		return fmt.Errorf("no eval declared in %s", f.target)
	}
	if f.output != "" {
		if err := writeEvalReport(f.output, report); err != nil {
			return err
		}
	}
	if !text {
		data, _ := json.MarshalIndent(report, "", "  ")
		fmt.Fprintf(out, "%s\n", data)
	}
	if runErr != nil {
		return runErr
	}
	failed := 0
	for _, e := range report.Evals {
		if !e.OK {
			failed++
		}
	}
	if text {
		fmt.Fprintf(out, "%d eval(s), %d failed, in %s\n", len(report.Evals), failed, time.Duration(report.MS)*time.Millisecond)
	}
	if failed > 0 {
		return fmt.Errorf("%d eval(s) failed", failed)
	}
	return nil
}

func parseEvalFile(file string) (*ast.Program, error) {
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
	return prog, nil
}

// evalItem turns res into its report entry, judging each scorer against its
// threshold and the baseline.
func evalItem(file string, res *interpreter.EvalResult, baseline map[string]map[string]float64, tolerance float64) evalReportItem {
	item := evalReportItem{Name: res.Name, File: file, Workflow: res.Workflow, Cases: len(res.CaseIDs), Repeat: res.Repeat,
		MS: res.Elapsed.Milliseconds(), OK: true, Scorers: res.Scorers, Scores: map[string]evalReportScore{}}
	for _, name := range res.Scorers {
		sum := res.Summary(name)
		// Judged on the mean as reported, so a baseline read back from a
		// report compares like with like.
		s := evalReportScore{Mean: round4(sum.Mean), Min: sum.Min, Max: sum.Max, Variation: round4(sum.Variation), Errors: sum.Errors}
		if t, ok := res.Thresholds[name]; ok {
			s.Threshold = &t
			s.BelowThreshold = s.Mean < t
		}
		if b, ok := baseline[res.Name][name]; ok {
			delta := round4(s.Mean - b)
			s.Baseline, s.Delta = &b, &delta
			s.Regressed = s.Mean < b-tolerance-1e-9
		}
		item.OK = item.OK && !s.BelowThreshold && !s.Regressed
		item.Scores[name] = s
	}
	for i, id := range res.CaseIDs {
		c := evalReportCase{ID: id}
		for _, run := range res.Runs {
			if run.Case != i {
				continue
			}
			r := evalReportRun{Repeat: run.Repeat, State: run.State, Error: auth.Redact(run.Error), MS: run.Elapsed.Milliseconds(), Scores: run.Scores}
			for name, msg := range run.ScoreErrors {
				if r.Errors == nil {
					r.Errors = map[string]string{}
				}
				r.Errors[name] = auth.Redact(msg)
			}
			c.Runs = append(c.Runs, r)
		}
		item.Results = append(item.Results, c)
	}
	return item
}

func round4(v float64) float64 {
	return float64(int64(v*10000+0.5)) / 10000
}

func printEvalItem(out io.Writer, item evalReportItem) {
	style := testReportStyle{color: isTerminalWriter(out)}
	fmt.Fprintf(out, "eval %s (%s) — %d case(s) × %d run(s), %s\n", item.Name, item.Workflow, item.Cases, item.Repeat,
		time.Duration(item.MS)*time.Millisecond)
	width := 0
	for _, name := range item.Scorers {
		width = max(width, len(name))
	}
	for _, name := range item.Scorers {
		s := item.Scores[name]
		line := fmt.Sprintf("  %-*s  %.2f", width, name, s.Mean)
		if item.Repeat > 1 {
			line += fmt.Sprintf("   variation %.2f", s.Variation)
		}
		if s.Threshold != nil {
			line += fmt.Sprintf("   threshold %.2f", *s.Threshold)
		}
		if s.Baseline != nil {
			line += fmt.Sprintf("   baseline %.2f (%+.2f)", *s.Baseline, *s.Delta)
		}
		switch {
		case s.BelowThreshold:
			line += "   " + style.red("✗ below threshold")
		case s.Regressed:
			line += "   " + style.red("✗ regressed")
		default:
			line += "   " + style.green("✓")
		}
		if s.Errors > 0 {
			line += fmt.Sprintf("   %d scorer error(s)", s.Errors)
		}
		fmt.Fprintln(out, line)
	}
	// The first failure of each kind, so a broken case or scorer is
	// visible without opening the report.
	shown := map[string]bool{}
	for _, c := range item.Results {
		for _, r := range c.Runs {
			if r.Error != "" && !shown["run"] {
				shown["run"] = true
				fmt.Fprintf(out, "  case %s, run %d %s: %s\n", c.ID, r.Repeat, r.State, r.Error)
			}
			for _, name := range item.Scorers {
				if msg, ok := r.Errors[name]; ok && !shown[name] {
					shown[name] = true
					fmt.Fprintf(out, "  scorer %s, case %s, run %d: %s\n", name, c.ID, r.Repeat, msg)
				}
			}
		}
	}
}

// readEvalBaseline reads a report a previous `mhl eval -o` wrote: each
// eval's mean per scorer, by eval name.
func readEvalBaseline(path string) (map[string]map[string]float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--baseline: %w", err)
	}
	var report evalReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("--baseline %s: not an mhl eval report: %w", path, err)
	}
	if report.Version != evalReportVersion {
		return nil, fmt.Errorf("--baseline %s: report version %d, want %d", path, report.Version, evalReportVersion)
	}
	means := map[string]map[string]float64{}
	for _, e := range report.Evals {
		means[e.Name] = map[string]float64{}
		for name, s := range e.Scores {
			means[e.Name][name] = s.Mean
		}
	}
	return means, nil
}

// writeEvalReport writes report to path, replacing it whole.
func writeEvalReport(path string, report evalReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// redactingWriter masks registered secrets in what a run prints under
// --verbose.
type redactingWriter struct{ w io.Writer }

func (r *redactingWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, auth.Redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
