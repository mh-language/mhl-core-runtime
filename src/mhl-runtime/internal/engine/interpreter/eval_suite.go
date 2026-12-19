package interpreter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/features/memory"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// An `eval` (ast.Eval) runs its workflow once per case and repeat, the way a
// test's Name.run(inputs: case.input) would (runWorkflowForTest), and scores
// each run with every scorer. A scorer gets the case and the run object and
// returns a number from 0 to 1, or true (1) / false (0). A scorer that fails
// or returns anything else scores 0 for that run, with its error recorded:
// the eval still finishes, and its thresholds decide.

// EvalOptions are what `mhl eval`'s flags set.
type EvalOptions struct {
	// Repeat and Concurrency, when positive, replace each eval's own.
	Repeat      int
	Concurrency int
	// Cache lets agents answer from their `cache:`. Off, every agent call
	// goes out again (WithoutAgentCache), so the repeats show variation.
	Cache bool
	// Only, when non-empty, names the evals to run.
	Only []string
	// Out, when set, receives each run's own output once it finishes,
	// under a header naming the eval, the case and the repeat. Nil discards
	// it.
	Out io.Writer
	// OnRun, when set, is called as each run is scored, from the goroutine
	// that ran it.
	OnRun func(eval string, run EvalRun)
}

// EvalRun is one run of one case, and its scores.
type EvalRun struct {
	// Case is the case's 0-based position; Repeat counts from 1.
	Case   int
	Repeat int
	// State is the run's: "completed", "paused", "broke" or "failed".
	State   string
	Error   string
	Elapsed time.Duration
	// Scores holds every scorer's score; ScoreErrors why a scorer scored 0
	// without deciding.
	Scores      map[string]float64
	ScoreErrors map[string]string
}

// EvalResult is one eval's runs.
type EvalResult struct {
	Name     string
	Workflow string
	// CaseIDs names each case: its `id`, else #n (1-based).
	CaseIDs    []string
	Repeat     int
	Scorers    []string
	Thresholds map[string]float64
	// Runs are ordered by case, then repeat.
	Runs    []EvalRun
	Elapsed time.Duration
}

// EvalScoreSummary aggregates one scorer over every run of an eval.
type EvalScoreSummary struct {
	Mean, Min, Max float64
	// Variation is how much the repeats of one case disagree: the mean,
	// over cases, of the standard deviation of a case's scores. 0 when every
	// repeat of every case scored the same, or with one repeat.
	Variation float64
	// Errors counts the runs the scorer could not score.
	Errors int
}

// Summary aggregates scorer over every run.
func (r *EvalResult) Summary(scorer string) EvalScoreSummary {
	var s EvalScoreSummary
	if len(r.Runs) == 0 {
		return s
	}
	s.Min, s.Max = math.Inf(1), math.Inf(-1)
	var sum float64
	perCase := map[int][]float64{}
	for _, run := range r.Runs {
		v := run.Scores[scorer]
		sum += v
		s.Min, s.Max = math.Min(s.Min, v), math.Max(s.Max, v)
		perCase[run.Case] = append(perCase[run.Case], v)
		if _, failed := run.ScoreErrors[scorer]; failed {
			s.Errors++
		}
	}
	s.Mean = sum / float64(len(r.Runs))
	var spread float64
	for _, scores := range perCase {
		spread += stddev(scores)
	}
	s.Variation = spread / float64(len(perCase))
	return s
}

func stddev(xs []float64) float64 {
	var mean float64
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	var sq float64
	for _, x := range xs {
		sq += (x - mean) * (x - mean)
	}
	return math.Sqrt(sq / float64(len(xs)))
}

// HasEvals reports whether prog declares an eval of its own.
func HasEvals(prog *ast.Program) bool {
	for _, d := range prog.Decls {
		if d.Eval != nil {
			return true
		}
	}
	return false
}

// RunEvals runs every eval prog declares, in source order (those opts.Only
// names, when set). file is the entry file: a `cases:` path is relative to
// its directory. It stops at the first eval that cannot run at all (a bad
// declaration, unreadable cases) and when goctx ends, returning the results
// so far.
func RunEvals(goctx context.Context, prog *ast.Program, file string, opts EvalOptions) ([]*EvalResult, error) {
	if goctx == nil {
		goctx = context.Background()
	}
	if !opts.Cache {
		goctx = WithoutAgentCache(goctx)
	}
	CheckSessionExtensions(prog)
	store, jsonStore := memory.NewKVStore(), memory.NewJSONStore()
	var results []*EvalResult
	for _, d := range prog.Decls {
		if d.Eval == nil || (len(opts.Only) > 0 && !containsString(opts.Only, d.Eval.Name)) {
			continue
		}
		res, err := runEval(goctx, prog, file, store, jsonStore, d.Eval, opts)
		if res != nil {
			results = append(results, res)
		}
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// evalCase is one case: input and decisions feed the run, the whole object
// goes to the scorers.
type evalCase struct {
	id        string
	object    map[string]any
	input     map[string]any
	decisions []any
}

func runEval(goctx context.Context, prog *ast.Program, file string, store *memory.KVStore, jsonStore *memory.JSONStore, decl *ast.Eval, opts EvalOptions) (res *EvalResult, err error) {
	cfg, err := ast.ReadEvalConfig(decl)
	if err != nil {
		return nil, err
	}
	declared, ok := findRunnableName(prog, cfg.Workflow)
	if !ok {
		return nil, fmt.Errorf("eval %q: workflow %s is not a declared pipeline or workflow", decl.Name, cfg.Workflow)
	}
	pipeline, err := runtime.FindPipeline(prog, declared)
	if err != nil {
		return nil, fmt.Errorf("eval %q: %w", decl.Name, err)
	}
	if pipeline.Loop {
		return nil, fmt.Errorf("eval %q: %s is a loop workflow, which an eval cannot run yet", decl.Name, cfg.Workflow)
	}
	repeat, concurrency := cfg.Repeat, cfg.Concurrency
	if opts.Repeat > 0 {
		repeat = opts.Repeat
	}
	if opts.Concurrency > 0 {
		concurrency = opts.Concurrency
	}

	goctx, span := telemetry.Start(goctx, "mhl.eval "+decl.Name,
		telemetry.Eval.String(decl.Name), telemetry.Workflow.String(declared))
	defer func() { telemetry.End(span, err) }()

	root := func(goctx context.Context, out io.Writer) *evalCtx {
		return &evalCtx{prog: prog, store: store, jsonStore: jsonStore, out: out, env: Env{}, file: file,
			aliasTypes: aliasTypesFor(prog), prompts: rootPrompts(goctx), goctx: goctx}
	}
	cases, err := loadEvalCases(root(goctx, io.Discard), decl.Name, cfg, file)
	if err != nil {
		return nil, err
	}
	res = &EvalResult{Name: decl.Name, Workflow: declared, Repeat: repeat, Thresholds: cfg.Thresholds}
	for _, c := range cases {
		res.CaseIDs = append(res.CaseIDs, c.id)
	}
	for _, s := range cfg.Scorers {
		res.Scorers = append(res.Scorers, s.Name)
	}
	start := time.Now()
	defer func() { res.Elapsed = time.Since(start) }()

	type job struct{ c, r int }
	jobs := make(chan job)
	runs := make([]EvalRun, len(cases)*repeat)
	var outMu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				var buf bytes.Buffer
				out := io.Discard
				if opts.Out != nil {
					out = &buf
				}
				run := runEvalCase(goctx, root, out, decl.Name, declared, cfg.Scorers, cases[j.c], j.c, j.r)
				runs[j.c*repeat+j.r-1] = run
				if opts.Out != nil {
					outMu.Lock()
					fmt.Fprintf(opts.Out, "--- eval %s, case %s, run %d/%d: %s\n", decl.Name, cases[j.c].id, j.r, repeat, run.State)
					_, _ = opts.Out.Write(buf.Bytes())
					outMu.Unlock()
				}
				if opts.OnRun != nil {
					opts.OnRun(decl.Name, run)
				}
			}
		}()
	}
feed:
	for c := range cases {
		for r := 1; r <= repeat; r++ {
			select {
			case jobs <- job{c, r}:
			case <-goctx.Done():
				break feed
			}
		}
	}
	close(jobs)
	wg.Wait()
	if err := goctx.Err(); err != nil {
		return res, err
	}
	res.Runs = runs
	return res, nil
}

// runEvalCase runs case c once and scores the run.
func runEvalCase(goctx context.Context, root func(context.Context, io.Writer) *evalCtx, out io.Writer, evalName, workflow string, scorers []ast.EvalScorer, c evalCase, index, repeat int) EvalRun {
	goctx, span := telemetry.Start(goctx, "mhl.eval.run",
		telemetry.Eval.String(evalName), telemetry.EvalCase.Int(index+1), telemetry.EvalRepeat.Int(repeat))
	defer telemetry.End(span, nil)
	ctx := root(goctx, out)
	result := EvalRun{Case: index, Repeat: repeat, Scores: map[string]float64{}}
	start := time.Now()
	inputs, _ := value.DeepCopy(c.input).(map[string]any)
	decisions, _ := value.DeepCopy(c.decisions).([]any)
	run, err := runWorkflowForTest(ctx, workflow, inputs, decisions, 0)
	result.Elapsed = time.Since(start)
	if err != nil {
		// The case itself could not run (an input of the wrong type, say):
		// a failed run, scored like any other.
		run = map[string]any{"ok": false, "state": "failed", "executed": []any{}, "vars": map[string]any{},
			"output": nil, "error": err.Error(), "step": "", "break_reason": nil, "pause_reason": nil,
			"awaiting": nil, "awaiting_inputs": nil}
	}
	run["ms"] = float64(result.Elapsed.Milliseconds())
	result.State, _ = run["state"].(string)
	result.Error, _ = run["error"].(string)

	for _, s := range scorers {
		v, err := callEvalScorer(ctx, s, c.object, run)
		if err == nil {
			v, err = scoreValue(v)
		}
		if err != nil {
			if result.ScoreErrors == nil {
				result.ScoreErrors = map[string]string{}
			}
			result.ScoreErrors[s.Name] = err.Error()
			result.Scores[s.Name] = 0
			continue
		}
		result.Scores[s.Name] = v.(float64)
	}
	return result
}

func callEvalScorer(ctx *evalCtx, s ast.EvalScorer, c map[string]any, run map[string]any) (any, error) {
	args := []any{value.DeepCopy(c), value.DeepCopy(run)}
	if s.Lambda != nil {
		v, err := evalExprAt(ctx, s.Expr, 0)
		if err != nil {
			return nil, err
		}
		closure, ok := v.(*Closure)
		if !ok {
			return nil, fmt.Errorf("scorer %s is not a lambda", s.Name)
		}
		return invokeClosureWithValues(closure, args, 0)
	}
	tool, found := findTool(ctx.prog, s.Tool)
	if !found || findToolMethod(tool, s.Method) == nil {
		return nil, fmt.Errorf("scorer %s: %s.%s is not a declared tool method", s.Name, s.Tool, s.Method)
	}
	if findToolMethod(tool, s.Method).Internal {
		return nil, fmt.Errorf("scorer %s: %s.%s is internal to tool %s", s.Name, s.Tool, s.Method, tool.Name)
	}
	return invokeToolMethod(ctx, tool, s.Method, args, 0)
}

// scoreValue reads what a scorer returned as a score.
func scoreValue(v any) (any, error) {
	switch v := v.(type) {
	case bool:
		if v {
			return 1.0, nil
		}
		return 0.0, nil
	case float64:
		if v < 0 || v > 1 || math.IsNaN(v) {
			return nil, fmt.Errorf("returned %v: a score is a number from 0 to 1", v)
		}
		return v, nil
	}
	return nil, fmt.Errorf("returned %s: a score is a number from 0 to 1, true or false", typeName(v))
}

// loadEvalCases reads cfg's cases: a jsonl file beside file, or the value of
// its expression, evaluated in ctx.
func loadEvalCases(ctx *evalCtx, evalName string, cfg ast.EvalConfig, file string) ([]evalCase, error) {
	var items []any
	var where func(i int) string
	if cfg.CasesFile != "" {
		path := cfg.CasesFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(file), path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("eval %q: cases: %w", evalName, err)
		}
		var lines []int
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
		for n := 1; scanner.Scan(); n++ {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var v any
			if err := json.Unmarshal([]byte(line), &v); err != nil {
				return nil, fmt.Errorf("eval %q: %s:%d: %w", evalName, cfg.CasesFile, n, err)
			}
			items = append(items, v)
			lines = append(lines, n)
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("eval %q: cases: %w", evalName, err)
		}
		where = func(i int) string { return fmt.Sprintf("%s:%d", cfg.CasesFile, lines[i]) }
	} else {
		v, err := evalExprAt(ctx, cfg.Cases, 0)
		if err != nil {
			return nil, fmt.Errorf("eval %q: cases: %w", evalName, err)
		}
		list, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("eval %q: cases must be a jsonl file or an array of cases, got %s", evalName, typeName(v))
		}
		items = list
		where = func(i int) string { return fmt.Sprintf("cases[%d]", i) }
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("eval %q: cases is empty", evalName)
	}
	cases := make([]evalCase, 0, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("eval %q: %s: a case is an object {input, expected, id?, decisions?}, got %s", evalName, where(i), typeName(item))
		}
		c := evalCase{id: fmt.Sprintf("#%d", i+1), object: obj, input: map[string]any{}}
		if raw, ok := obj["input"]; ok && raw != nil {
			if c.input, ok = raw.(map[string]any); !ok {
				return nil, fmt.Errorf("eval %q: %s: input must be an object of the workflow's inputs, got %s", evalName, where(i), typeName(raw))
			}
		}
		if raw, ok := obj["decisions"]; ok && raw != nil {
			if c.decisions, ok = raw.([]any); !ok {
				return nil, fmt.Errorf("eval %q: %s: decisions must be an array, got %s", evalName, where(i), typeName(raw))
			}
		}
		switch id := obj["id"].(type) {
		case string:
			if id != "" {
				c.id = id
			}
		case float64:
			c.id = fmt.Sprint(id)
		}
		cases = append(cases, c)
	}
	return cases, nil
}
