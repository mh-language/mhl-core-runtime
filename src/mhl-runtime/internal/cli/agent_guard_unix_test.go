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

// runGuardSource writes src as main.mh in a fresh dir and runs it with
// `mhl run` plus args, returning the output and the run error. src may use
// $DIR for that directory.
func runGuardSource(t *testing.T, src string, args ...string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	if err := os.WriteFile(main, []byte(strings.ReplaceAll(src, "$DIR", dir)), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	var buf bytes.Buffer
	err := cli.Run(append([]string{"run", main}, args...), &buf)
	return buf.String(), dir, err
}

// countingAgent is an agent that appends a line to $DIR/<name> each time it
// runs and answers with that count.
func countingAgent(name, guard, extra string) string {
	if guard != "" {
		guard = "guard: " + guard
	}
	return `
agent ` + name + ` {
    command: "sh"
    args: ["-c", "echo x >> $DIR/` + name + `; wc -l < $DIR/` + name + ` | tr -d ' '"]
    ` + guard + `
    ` + extra + `
}
`
}

// An input refusal fails the call before anything starts, and the step fails
// with kind "guardrail" naming the check.
func TestAgentGuardInputRefusalStartsNothing(t *testing.T) {
	out, dir, err := runGuardSource(t, countingAgent("A", `{ input: [(text) -> !text.contains("secret")] }`, `retry: { max_attempts: 3, delay: 1ms }`)+`
workflow W {
    step S { A.run(prompt: "a secret plan") }
}
`, "--format", "json")
	if err == nil {
		t.Fatalf("run succeeded:\n%s", out)
	}
	if attempts(t, filepath.Join(dir, "A")) != 0 {
		t.Error("the agent ran despite the input refusal")
	}
	var res struct {
		Kind  string            `json:"kind"`
		Step  string            `json:"step"`
		Error string            `json:"error"`
		Guard map[string]string `json:"guard"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out)
	}
	if res.Kind != "guardrail" || res.Step != "S" {
		t.Errorf("kind/step = %q/%q, want guardrail/S", res.Kind, res.Step)
	}
	if want := (map[string]string{"agent": "A", "phase": "input", "check": "#1"}); !equalMaps(res.Guard, want) {
		t.Errorf("guard = %v, want %v", res.Guard, want)
	}
	if !strings.Contains(res.Error, `input guard #1 refused: no reason given`) {
		t.Errorf("error = %q", res.Error)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A refused response fails its attempt: retry_on "guardrail" asks again,
// a retry_on that does not name it does not.
func TestAgentGuardOutputRefusalAndRetryOn(t *testing.T) {
	refuseOne := `{ output: [(text) -> { if (text == "1") { return { ok: false, reason: "first answer" } } return true }] }`

	out, dir, err := runGuardSource(t, countingAgent("A", refuseOne, `retry: { max_attempts: 3, delay: 1ms, retry_on: ["guardrail"] }`)+`
workflow W {
    step S { log("got " + A.run(prompt: "p")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "got 2") || attempts(t, filepath.Join(dir, "A")) != 2 {
		t.Errorf("want the second attempt's answer after one refusal; attempts=%d\n%s", attempts(t, filepath.Join(dir, "A")), out)
	}

	out, dir, err = runGuardSource(t, countingAgent("A", refuseOne, `retry: { max_attempts: 3, delay: 1ms, retry_on: ["timeout"] }`)+`
workflow W {
    step S { A.run(prompt: "p") }
}
`)
	if err == nil || !strings.Contains(err.Error(), "output guard #1 refused: first answer") {
		t.Fatalf("err = %v, want the refusal\n%s", err, out)
	}
	if n := attempts(t, filepath.Join(dir, "A")); n != 1 {
		t.Errorf("attempts = %d, want 1: retry_on does not name guardrail", n)
	}
}

// A check that cannot decide fails the call: no retry, no fallback.
func TestAgentGuardFaultIsNotRetriedNorFallenBack(t *testing.T) {
	for name, check := range map[string]string{
		"raises":          `(text) -> fail("policy down")`,
		"returns a value": `(text) -> "yes"`,
		"unknown key":     `(text) -> { return { ok: true, why: "x" } }`,
	} {
		t.Run(name, func(t *testing.T) {
			out, dir, err := runGuardSource(t, countingAgent("A", `{ output: [`+check+`] }`, `retry: { max_attempts: 3, delay: 1ms }
    fallback: [B]`)+countingAgent("B", "", "")+`
workflow W {
    step S { A.run(prompt: "p") }
}
`, "--format", "json")
			if err == nil {
				t.Fatalf("run succeeded:\n%s", out)
			}
			if n := attempts(t, filepath.Join(dir, "A")); n != 1 {
				t.Errorf("attempts = %d, want 1", n)
			}
			if n := attempts(t, filepath.Join(dir, "B")); n != 0 {
				t.Errorf("the fallback ran %d time(s)", n)
			}
			var res struct{ Kind, Error string }
			_ = json.Unmarshal([]byte(out), &res)
			if res.Kind != "step_failed" || !strings.Contains(res.Error, "output guard #1:") {
				t.Errorf("kind/error = %q/%q, want step_failed and the check's error", res.Kind, res.Error)
			}
		})
	}
}

// The guard is the called agent's: a fallback's response passes through it,
// and a refusal from the last leg is what the call reports.
func TestAgentGuardChecksFallbackResponses(t *testing.T) {
	out, _, err := runGuardSource(t, `
agent Primary {
    command: "sh"
    args: ["-c", "echo BAD"]
    guard: { output: [(text) -> text != "BAD"] }
    fallback: [Leaky, Good]
}
agent Leaky {
    command: "sh"
    args: ["-c", "echo BAD"]
}
agent Good {
    command: "sh"
    args: ["-c", "echo good"]
}
workflow W {
    step S { log("got " + Primary.run(prompt: "p")) }
}
`)
	if err != nil || !strings.Contains(out, "got good") {
		t.Fatalf("err = %v, want the second fallback's answer\n%s", err, out)
	}
}

// A refused response is never cached, and a cached one the guard now refuses
// is asked for again.
func TestAgentGuardAndCache(t *testing.T) {
	out, dir, err := runGuardSource(t, countingAgent("A", `{ output: [(text) -> fs.read("$DIR/mode") == "open" || text != "1"] }`, `cache: { ttl: 1h }`)+`
workflow W {
    step S {
        fs.write("$DIR/mode", "strict")
        try { A.run(prompt: "p") } catch (e) { log("refused") }
        fs.write("$DIR/mode", "open")
        log("second " + A.run(prompt: "p"))   // not "1": the refusal was not cached
        log("third " + A.run(prompt: "p"))    // cached
        fs.write("$DIR/mode", "strict")
        log("fourth " + A.run(prompt: "p"))   // cached "2" still passes
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"refused", "second 2", "third 2", "fourth 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
	if n := attempts(t, filepath.Join(dir, "A")); n != 2 {
		t.Errorf("attempts = %d, want 2", n)
	}

	// A cached "1" that a stricter guard now refuses: the call goes out again.
	out, dir, err = runGuardSource(t, countingAgent("A", `{ output: [(text) -> fs.read("$DIR/mode") == "open" || text != "1"] }`, `cache: { ttl: 1h }`)+`
workflow W {
    step S {
        fs.write("$DIR/mode", "open")
        log("first " + A.run(prompt: "p"))
        fs.write("$DIR/mode", "strict")
        log("second " + A.run(prompt: "p"))
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "first 1") || !strings.Contains(out, "second 2") {
		t.Errorf("want the cached answer refused and replaced\n%s", out)
	}
}

// --format jsonl reports each check as a "guard" event, and the step's
// stop_failure hook sees reason "guardrail".
func TestAgentGuardEventsAndStopFailure(t *testing.T) {
	out, _, err := runGuardSource(t, `
tool Policy {
    no_secrets(text: string) -> {
        if (text.contains("sk-")) {
            return { ok: false, reason: "quotes a key" }
        }
        return true
    }
}
agent Echo {
    command: "echo"
    guard: { input: [(text) -> true], output: [Policy.no_secrets] }
}
workflow W {
    on stop_failure(f) { log("reason=" + f.reason) }
    step S { Echo.run(prompt: "sk-1") }
}
`, "--format", "jsonl")
	if err == nil {
		t.Fatalf("run succeeded:\n%s", out)
	}
	var guards []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev["type"] == "guard" {
			guards = append(guards, ev)
		}
	}
	if len(guards) != 2 {
		t.Fatalf("guard events = %v, want 2\n%s", guards, out)
	}
	in, outEv := guards[0], guards[1]
	if in["phase"] != "input" || in["check"] != "#1" || in["ok"] != true || in["step"] != "S" || in["agent"] != "Echo" {
		t.Errorf("input event = %v", in)
	}
	if outEv["phase"] != "output" || outEv["check"] != "Policy.no_secrets" || outEv["ok"] != false || outEv["reason"] != "quotes a key" {
		t.Errorf("output event = %v", outEv)
	}
	if _, ok := in["reason"]; ok {
		t.Errorf("a passing check reported a reason: %v", in)
	}
	if !strings.Contains(out, "reason=guardrail") {
		t.Errorf("stop_failure did not see reason guardrail\n%s", out)
	}
}
