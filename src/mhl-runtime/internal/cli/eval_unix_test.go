//go:build !windows

package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

// evalReport mirrors the fields of `mhl eval`'s JSON report the tests read.
type evalReport struct {
	Version int  `json:"version"`
	OK      bool `json:"ok"`
	Evals   []struct {
		Name     string `json:"name"`
		Workflow string `json:"workflow"`
		Cases    int    `json:"cases"`
		Repeat   int    `json:"repeat"`
		OK       bool   `json:"ok"`
		Scores   map[string]struct {
			Mean           float64  `json:"mean"`
			Min            float64  `json:"min"`
			Max            float64  `json:"max"`
			Variation      float64  `json:"variation"`
			Errors         int      `json:"errors"`
			Threshold      *float64 `json:"threshold"`
			Baseline       *float64 `json:"baseline"`
			Delta          *float64 `json:"delta"`
			BelowThreshold bool     `json:"below_threshold"`
			Regressed      bool     `json:"regressed"`
		} `json:"scores"`
		Results []struct {
			ID   string `json:"id"`
			Runs []struct {
				Repeat int                `json:"repeat"`
				State  string             `json:"state"`
				Error  string             `json:"error"`
				Scores map[string]float64 `json:"scores"`
				Errors map[string]string  `json:"errors"`
			} `json:"runs"`
		} `json:"results"`
	} `json:"evals"`
}

// evalDir writes files (name → content, $DIR replaced by the dir) into a
// fresh directory and returns it.
func evalDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.ReplaceAll(content, "$DIR", dir)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runEval(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	err := cli.Run(append([]string{"eval"}, args...), &buf)
	return buf.String(), err
}

func readEvalReport(t *testing.T, path string) evalReport {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r evalReport
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("report: %v\n%s", err, data)
	}
	return r
}

// upper is a workflow that upper-cases its input through an agent.
const upper = `
agent Upper {
    command: "sh"
    args: ["-c", "printf '%s' \"$0\" | tr a-z A-Z"]
}
workflow Shout {
    input text: string
    var said = ""
    output: { said: said }
    step S { said = Upper.run(prompt: text) }
}
`

// Every case runs its workflow repeat times; each scorer scores every run,
// the report holds each scorer's mean against its threshold, and a mean
// below a threshold fails the command.
func TestEvalScoresCasesAgainstThresholds(t *testing.T) {
	dir := evalDir(t, map[string]string{
		"cases.jsonl": `{"id": "hi", "input": {"text": "hi"}, "expected": "HI"}

{"input": {"text": "abc"}, "expected": "nope"}
`,
		"main.mh": upper + `
tool Rubric {
    short(c: object, run: object): number -> {
        if (run.output.said.size() <= 2) { return 1 }
        return 0.5
    }
}
eval Quality {
    workflow: Shout
    cases: "cases.jsonl"
    repeat: 2
    concurrency: 2
    score: {
        exact: (c, run) -> run.output.said == c.expected
        short: Rubric.short
    }
    threshold: { exact: 0.5 }
}
eval Strict {
    workflow: Shout
    cases: [{ input: { text: "x" }, expected: "y" }]
    score: { exact: (c, run) -> run.output.said == c.expected }
    threshold: { exact: 1 }
}
`,
	})
	report := filepath.Join(dir, "report.json")
	out, err := runEval(t, filepath.Join(dir, "main.mh"), "-o", report)
	if err == nil || !strings.Contains(err.Error(), "1 eval(s) failed") {
		t.Fatalf("err = %v, want Strict to fail\n%s", err, out)
	}
	for _, want := range []string{"eval Quality (Shout) — 2 case(s) × 2 run(s)", "exact  0.50   variation 0.00   threshold 0.50   ✓", "short  0.75", "✗ below threshold"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
	r := readEvalReport(t, report)
	if r.Version != 1 || r.OK || len(r.Evals) != 2 {
		t.Fatalf("report = %+v", r)
	}
	q := r.Evals[0]
	if !q.OK || q.Cases != 2 || q.Repeat != 2 || q.Scores["exact"].Mean != 0.5 || q.Scores["short"].Mean != 0.75 {
		t.Errorf("Quality = %+v", q)
	}
	if len(q.Results) != 2 || q.Results[0].ID != "hi" || q.Results[1].ID != "#2" || len(q.Results[0].Runs) != 2 {
		t.Fatalf("results = %+v", q.Results)
	}
	if run := q.Results[0].Runs[1]; run.Repeat != 2 || run.State != "completed" || run.Scores["exact"] != 1 {
		t.Errorf("case hi, run 2 = %+v", run)
	}
	if s := r.Evals[1].Scores["exact"]; r.Evals[1].OK || !s.BelowThreshold || s.Threshold == nil || *s.Threshold != 1 {
		t.Errorf("Strict = %+v", r.Evals[1])
	}

	// --eval runs only the named eval.
	out, err = runEval(t, filepath.Join(dir, "main.mh"), "--eval", "Quality")
	if err != nil || strings.Contains(out, "Strict") {
		t.Errorf("--eval Quality: err = %v\n%s", err, out)
	}
}

// --baseline compares each mean with the mean an earlier report recorded,
// as printed and in the JSON report.
func TestEvalBaseline(t *testing.T) {
	dir := evalDir(t, map[string]string{
		"main.mh": upper + `
eval Quality {
    workflow: Shout
    cases: [{ input: { text: "a" } }, { input: { text: "b" } }, { input: { text: "c" } }]
    score: { not_b: (c, run) -> run.output.said != "B" }
}
`,
	})
	main, base := filepath.Join(dir, "main.mh"), filepath.Join(dir, "base.json")
	if out, err := runEval(t, main, "-o", base); err != nil {
		t.Fatalf("baseline run: %v\n%s", err, out)
	}
	// 2/3, recorded as 0.6667: the same run read back is not a regression.
	if out, err := runEval(t, main, "--baseline", base); err != nil || !strings.Contains(out, "baseline 0.67 (+0.00)   ✓") {
		t.Fatalf("unchanged: err = %v\n%s", err, out)
	}
	out, err := runEval(t, main, "--baseline", base, "--format", "json")
	if err != nil {
		t.Fatalf("--format json: %v\n%s", err, out)
	}
	var r evalReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("--format json: %v\n%s", err, out)
	}
	s := r.Evals[0].Scores["not_b"]
	if s.Mean != 0.6667 || s.Baseline == nil || *s.Baseline != 0.6667 || s.Delta == nil || *s.Delta != 0 || s.Regressed {
		t.Errorf("not_b = %+v", s)
	}
	if _, err := runEval(t, main, "--baseline", filepath.Join(dir, "missing.json")); err == nil {
		t.Error("a missing baseline was accepted")
	}
}

// A regression is judged against --tolerance.
func TestEvalBaselineTolerance(t *testing.T) {
	dir := evalDir(t, map[string]string{
		"main.mh": upper + `
eval Quality {
    workflow: Shout
    cases: [{ input: { text: "a" } }, { input: { text: "b" } }, { input: { text: "c" } }, { input: { text: "d" } }]
    score: { pass: (c, run) -> !fs.read("$DIR/failing").contains(run.output.said) }
}
`,
		"failing": "",
	})
	main, base := filepath.Join(dir, "main.mh"), filepath.Join(dir, "base.json")
	if out, err := runEval(t, main, "-o", base); err != nil {
		t.Fatalf("baseline run: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "failing"), []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 1.00 → 0.75: a regression at the default tolerance of 0 ...
	out, err := runEval(t, main, "--baseline", base)
	if err == nil || !strings.Contains(out, "baseline 1.00 (-0.25)") || !strings.Contains(out, "✗ regressed") {
		t.Fatalf("err = %v, want a regression\n%s", err, out)
	}
	// ... but not within --tolerance 0.25.
	if out, err := runEval(t, main, "--baseline", base, "--tolerance", "0.25"); err != nil {
		t.Fatalf("within tolerance: %v\n%s", err, out)
	}
}

// Agents do not answer from their cache: unless --cache is given, so every
// repeat calls the model; the variation shows how much repeats disagree.
func TestEvalCacheAndVariation(t *testing.T) {
	files := map[string]string{
		"main.mh": `
agent Count {
    command: "sh"
    args: ["-c", "echo x >> $DIR/calls; wc -l < $DIR/calls | tr -d ' '"]
    cache: { ttl: 1h }
}
workflow W {
    var n = ""
    output: { n: n }
    step S { n = Count.run(prompt: "same prompt") }
}
eval Parity {
    workflow: W
    cases: [{ input: {} }]
    repeat: 4
    score: { even: (c, run) -> run.output.n == "2" || run.output.n == "4" }
}
`,
	}
	dir := evalDir(t, files)
	out, err := runEval(t, filepath.Join(dir, "main.mh"))
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	if n := attempts(t, filepath.Join(dir, "calls")); n != 4 {
		t.Errorf("calls = %d, want 4: a repeat answered from the cache", n)
	}
	if !strings.Contains(out, "even  0.50   variation 0.50") {
		t.Errorf("want mean 0.50 and variation 0.50\n%s", out)
	}

	dir = evalDir(t, files)
	if out, err := runEval(t, filepath.Join(dir, "main.mh"), "--cache"); err != nil || !strings.Contains(out, "variation 0.00") {
		t.Errorf("--cache: err = %v\n%s", err, out)
	}
	if n := attempts(t, filepath.Join(dir, "calls")); n != 1 {
		t.Errorf("--cache: calls = %d, want 1", n)
	}
}

// A scorer that fails, or returns anything but a score, scores 0 with its
// error reported; a case that cannot run is a failed run, still scored.
func TestEvalScorerAndCaseErrors(t *testing.T) {
	dir := evalDir(t, map[string]string{
		"main.mh": upper + `
eval Broken {
    workflow: Shout
    cases: [{ input: { text: "a" } }, { id: "no-text", input: {} }]
    score: {
        ran: (c, run) -> run.ok
        too_high: (c, run) -> 2
        a_string: (c, run) -> "yes"
        raises: (c, run) -> fail("judge down")
    }
}
`,
	})
	report := filepath.Join(dir, "r.json")
	out, err := runEval(t, filepath.Join(dir, "main.mh"), "-o", report)
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	r := readEvalReport(t, report)
	e := r.Evals[0]
	if e.Scores["ran"].Mean != 0.5 {
		t.Errorf("ran = %+v, want 0.5", e.Scores["ran"])
	}
	for name, want := range map[string]string{
		"too_high": "returned 2: a score is a number from 0 to 1",
		"a_string": "returned string: a score is a number from 0 to 1, true or false",
		"raises":   "judge down",
	} {
		if s := e.Scores[name]; s.Mean != 0 || s.Errors != 2 {
			t.Errorf("%s = %+v, want 0 with 2 errors", name, s)
		}
		if msg := e.Results[0].Runs[0].Errors[name]; !strings.Contains(msg, want) {
			t.Errorf("%s error = %q, want %q", name, msg, want)
		}
	}
	bad := e.Results[1].Runs[0]
	if bad.State != "failed" || !strings.Contains(bad.Error, "text") {
		t.Errorf("case no-text = %+v, want a failed run naming the missing input", bad)
	}
	if !strings.Contains(out, "scorer raises, case #1, run 1: ") || !strings.Contains(out, "case no-text, run 1 failed: ") {
		t.Errorf("output does not show the first errors\n%s", out)
	}
}

// Bad cases and bad invocations fail before anything runs.
func TestEvalRefusals(t *testing.T) {
	dir := evalDir(t, map[string]string{
		"main.mh": upper + `
eval FromFile {
    workflow: Shout
    cases: "cases.jsonl"
    score: { ok: (c, run) -> run.ok }
}
`,
		"cases.jsonl": "{\"input\": {\"text\": \"a\"}}\n[1, 2]\n",
		"none.mh":     upper,
	})
	if _, err := runEval(t, filepath.Join(dir, "main.mh")); err == nil || !strings.Contains(err.Error(), "cases.jsonl:2: a case is an object") {
		t.Errorf("err = %v, want the line of the bad case", err)
	}
	if _, err := runEval(t, filepath.Join(dir, "none.mh")); err == nil || !strings.Contains(err.Error(), "no eval declared") {
		t.Errorf("err = %v, want no eval declared", err)
	}
	for _, args := range [][]string{{}, {"x.mh", "--repeat", "0"}, {"x.mh", "--tolerance", "0.1"}, {"x.mh", "--format", "jsonl"}, {"x.mh", "--bogus"}} {
		if _, err := runEval(t, args...); err == nil {
			t.Errorf("mhl eval %v succeeded", args)
		}
	}
}
