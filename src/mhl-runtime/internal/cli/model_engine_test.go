package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry/telemetrytest"
)

// fakeModel is an in-process `model` extension standing in for a provider
// package: its generate replays the tool calls a declaration's `calls`
// property scripts, through the ToolCaller the host passes, and answers with
// what it saw — so a test drives the whole tool loop without a network.
type fakeModel struct{}

// fakeModelSeen records what the last generate received, for assertions.
var fakeModelSeen struct {
	sync.Mutex
	prompt string
	schema any
	tools  []any
}

func (fakeModel) ID() string      { return "test.model" }
func (fakeModel) Version() string { return "0.0.1" }
func (fakeModel) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{
		Kind: extension.ModelKind,
		Properties: []extension.PropertySpec{
			{Name: "calls", Type: "array"},
			{Name: "reply", Type: "string"},
			{Name: "sleep_ms", Type: "number"},
		},
		Methods: []extension.MethodSpec{{Name: extension.ModelMethod, Signature: "generate(prompt: string, schema?: object, tools?: array): object"}},
	}}
}
func (fakeModel) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (fakeModel) Bind(d extension.Declaration, _ extension.HostContext) (extension.Instance, error) {
	return fakeModelInstance{}, nil
}

type fakeModelInstance struct{}

func (fakeModelInstance) Methods() []extension.MethodSpec { return nil }
func (fakeModelInstance) Call(ctx context.Context, req extension.CallRequest) (extension.Value, error) {
	props := map[string]any{}
	for _, p := range req.Declaration.Props {
		props[p.Name] = p.Value
	}
	fakeModelSeen.Lock()
	fakeModelSeen.prompt, _ = req.NamedArgs["prompt"].(string)
	fakeModelSeen.schema = req.NamedArgs["schema"]
	fakeModelSeen.tools, _ = req.NamedArgs["tools"].([]any)
	fakeModelSeen.Unlock()
	if ms, ok := props["sleep_ms"].(float64); ok {
		select {
		case <-time.After(time.Duration(ms) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	caller := extension.ToolCallerFrom(ctx)
	var lines []string
	calls, _ := props["calls"].([]any)
	for _, c := range calls {
		call := c.(map[string]any)
		args, _ := call["arguments"].(map[string]any)
		v, err := caller(ctx, call["tool"].(string), args)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%s -> error: %v", call["tool"], err))
			continue
		}
		b, _ := json.Marshal(v)
		lines = append(lines, fmt.Sprintf("%s -> %s", call["tool"], b))
	}
	reply, _ := props["reply"].(string)
	return map[string]any{
		"text":  strings.TrimSpace(reply + "\n" + strings.Join(lines, "\n")),
		"usage": map[string]any{"input_tokens": float64(120), "output_tokens": float64(30)},
		"turns": float64(len(calls) + 1),
	}, nil
}

// fakeProbe is an extension a tool calls: offered() reports whether the
// call's ctx still carries the model's ToolCaller, which it must not.
type fakeProbe struct{}

func (fakeProbe) ID() string      { return "test.probe" }
func (fakeProbe) Version() string { return "0.0.1" }
func (fakeProbe) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{Kind: "probe",
		Methods: []extension.MethodSpec{{Name: "offered", Signature: "offered(): bool"}}}}
}
func (fakeProbe) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (fakeProbe) Bind(extension.Declaration, extension.HostContext) (extension.Instance, error) {
	return fakeProbe{}, nil
}
func (fakeProbe) Methods() []extension.MethodSpec { return nil }
func (fakeProbe) Call(ctx context.Context, _ extension.CallRequest) (extension.Value, error) {
	return extension.ToolCallerFrom(ctx) != nil, nil
}

func init() {
	extension.RegisterBuiltin(fakeModel{})
	extension.RegisterBuiltin(fakeProbe{})
}

// runModelSource writes src as main.mh and runs it, returning the output.
func runModelSource(t *testing.T, src string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	if err := os.WriteFile(main, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := cli.Run([]string{"run", main}, &buf)
	return buf.String(), err
}

const modelTools = `
tool Repo {
    /// Reads a file of the repository.
    read(path: string, limit: number = 100): string -> "contents of ${path} (${limit})"
    secret(): string -> env("MODEL_TEST_TOKEN")
    internal hidden(): string -> "no"
}
tool Math {
    add(a: number, b: number): number -> a + b
}
`

func TestModelEngineRunsTheToolLoop(t *testing.T) {
	rec := telemetrytest.Record(t)
	out, err := runModelSource(t, modelTools+`
extension model Fake from "test.model" {
    reply: "done"
    calls: [
        { tool: "Repo-read", arguments: { path: "a.txt" } },
        { tool: "Math-add", arguments: { a: 1, b: 2 } }
    ]
}
agent Coder {
    engine: Fake
    tools: [Repo.read, Math]
}
workflow W {
    step S { log.info("reply: " + Coder.run(prompt: "fix it")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"reply: done", `Repo-read -> "contents of a.txt (100)"`, "Math-add -> 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	fakeModelSeen.Lock()
	tools := fakeModelSeen.tools
	prompt := fakeModelSeen.prompt
	fakeModelSeen.Unlock()
	if prompt != "fix it" {
		t.Errorf("prompt = %q", prompt)
	}
	byName := map[string]map[string]any{}
	for _, tl := range tools {
		spec := tl.(map[string]any)
		byName[spec["name"].(string)] = spec
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	// A whole tool offers its methods that are not internal.
	if fmt.Sprint(names) != "[Math-add Repo-read]" {
		t.Fatalf("tools offered = %v", names)
	}
	read := byName["Repo-read"]
	if read["description"] != "Reads a file of the repository." {
		t.Errorf("description = %q, want the method's /// doc", read["description"])
	}
	schema, _ := json.Marshal(read["input_schema"])
	for _, want := range []string{`"path":{"type":"string"}`, `"limit":{"type":"number"}`, `"required":["path"]`, `"additionalProperties":false`} {
		if !strings.Contains(string(schema), want) {
			t.Errorf("input_schema %s lacks %s", schema, want)
		}
	}
	if d := byName["Math-add"]["description"]; d != "Math.add(a: number, b: number): number" {
		t.Errorf("an undocumented method's description = %q, want its signature", d)
	}

	var attempt string
	tools2 := map[string]string{}
	for _, s := range rec.Spans() {
		switch s.Name {
		case "mhl.agent.attempt":
			attempt = s.SpanID
			if s.Attributes["mhl.agent.input_tokens"] != 120 || s.Attributes["mhl.agent.output_tokens"] != 30 || s.Attributes["mhl.agent.turns"] != 3 {
				t.Errorf("attempt span attributes = %v", s.Attributes)
			}
		case "mhl.tool Repo.read", "mhl.tool Math.add":
			tools2[s.Name] = s.ParentSpanID
		case "mhl.agent Coder":
			if s.Attributes["mhl.agent.engine"] != "model/Fake" {
				t.Errorf("engine attribute = %v", s.Attributes["mhl.agent.engine"])
			}
		}
	}
	if len(tools2) != 2 {
		t.Fatalf("tool spans = %v", tools2)
	}
	for name, parent := range tools2 {
		if parent != attempt {
			t.Errorf("%s is not a child of the attempt span", name)
		}
	}
}

func TestModelEngineToolErrorsGoBackToTheModel(t *testing.T) {
	t.Setenv("MODEL_TEST_TOKEN", "tok-0123456789")
	out, err := runModelSource(t, modelTools+`
extension model Fake from "test.model" {
    calls: [
        { tool: "Repo-read", arguments: { path: 3 } },
        { tool: "Repo-read", arguments: {} },
        { tool: "Repo-read", arguments: { path: "a", mode: "x" } },
        { tool: "Repo-hidden", arguments: {} },
        { tool: "Repo-secret", arguments: {} },
        { tool: "Pad-pad", arguments: { text: "a", fill: "-" } },
        { tool: "Pad-pad", arguments: { text: "a", width: 2 } }
    ]
}
tool Pad {
    pad(text: string, width: number = 8, fill: string = "."): string -> "${text}|${width}|${fill}"
}
agent Coder {
    engine: Fake
    tools: [Repo, Pad]
}
workflow W {
    step S { log.info(Coder.run(prompt: "go")) }
}
`)
	if err != nil {
		t.Fatalf("a failing tool failed the call: %v\n%s", err, out)
	}
	for _, want := range []string{
		`Repo-read -> error: tool "Repo": read`, // the argument's type is checked
		`Repo-read -> error: Repo.read: missing argument "path"`,
		`Repo-read -> error: Repo.read has no parameter "mode"`,
		`Repo-hidden -> error: no tool "Repo-hidden": the agent offers Pad-pad, Repo-read, Repo-secret`,
		`Repo-secret -> "[REDACTED]"`,
		`Pad-pad -> error: Pad.pad: give "width" too`, // a skipped default is never misplaced
		`Pad-pad -> "a|2|."`,                          // trailing ones take their defaults
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tok-0123456789") {
		t.Errorf("a secret a tool returned reached the model:\n%s", out)
	}
}

// A tool runs without the model's ToolCaller: an extension it calls cannot
// call the agent's tools back.
func TestModelEngineToolsDoNotLeakIntoNestedCalls(t *testing.T) {
	out, err := runModelSource(t, `
extension probe P from "test.probe" { }
tool Leak {
    check(): bool -> P.offered()
}
extension model Fake from "test.model" {
    calls: [{ tool: "Leak-check", arguments: {} }]
}
agent Coder {
    engine: Fake
    tools: [Leak.check]
}
workflow W {
    step S { log.info(Coder.run(prompt: "go")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Leak-check -> false") {
		t.Errorf("an extension a tool called saw the model's tools:\n%s", out)
	}
}

func TestModelEngineTimeoutAndSchema(t *testing.T) {
	out, err := runModelSource(t, `
extension model Slow from "test.model" {
    sleep_ms: 2000
}
agent Coder {
    engine: Slow
    timeout: 100ms
}
workflow W {
    step S { log.info(Coder.run(prompt: "go")) }
}
`)
	if err == nil || !strings.Contains(err.Error(), `agent "Coder" timeout after 100ms`) {
		t.Fatalf("err = %v\n%s", err, out)
	}

	out, err = runModelSource(t, `
extension model Fake from "test.model" { reply: "{}" }
agent Coder { engine: Fake }
workflow W {
    step S { log.info(Coder.run(prompt: "go", schema: "{\"type\": \"object\"}")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	fakeModelSeen.Lock()
	schema := fakeModelSeen.schema
	fakeModelSeen.Unlock()
	if fmt.Sprint(schema) != "map[type:object]" {
		t.Errorf("schema passed = %#v, want the parsed object", schema)
	}
}

func TestModelEngineRefusals(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"tools on a cli agent", modelTools + `
agent Coder {
    command: "echo"
    tools: [Repo.read]
}
workflow W { step S { Coder.run(prompt: "x") } }
`, `agent "Coder": tools needs a model engine`},
		{"a subprocess property on a model agent", `
extension model Fake from "test.model" { reply: "x" }
agent Coder {
    engine: Fake
    command: "echo"
}
workflow W { step S { Coder.run(prompt: "x") } }
`, `agent "Coder": command does not apply to a model engine`},
		{"an undeclared engine", `
agent Coder { engine: Nope }
workflow W { step S { Coder.run(prompt: "x") } }
`, `engine Nope is not a declared extension`},
		{"an internal method", modelTools + `
extension model Fake from "test.model" { reply: "x" }
agent Coder {
    engine: Fake
    tools: [Repo.hidden]
}
workflow W { step S { Coder.run(prompt: "x") } }
`, `Repo.hidden is internal`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runModelSource(t, tt.src)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q\n%s", err, tt.want, out)
			}
		})
	}
}
