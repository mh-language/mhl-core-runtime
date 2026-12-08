package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

func digestOf(t *testing.T, src string) string {
	t.Helper()
	return digestOfPipeline(t, src, "Release")
}

func digestOfPipeline(t *testing.T, src, pipeline string) string {
	t.Helper()
	prog, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return runtime.DefinitionDigest(prog, pipeline)
}

const digestBaseSrc = `
pipeline Release {
    input env: string
    var url = ""
    step Build { url = "https://" + env }
    step Ship  { log("shipping " + url) }
}
`

func TestDefinitionDigestIsStableAndPositionInsensitive(t *testing.T) {
	a := digestOf(t, digestBaseSrc)
	if a != digestOf(t, digestBaseSrc) {
		t.Fatal("digest is not deterministic for the same source")
	}

	// Comments and blank lines are not part of the AST — digest must not move.
	withComments := `
// a leading comment
pipeline Release {
    input env: string

    var url = ""   // trailing comment

    step Build { url = "https://" + env }


    step Ship  { log("shipping " + url) }
}
`
	if got := digestOf(t, withComments); got != a {
		t.Fatalf("comment/whitespace-only edit changed the digest:\n base=%s\n edit=%s", a, got)
	}
}

func TestDefinitionDigestTracksLogicChanges(t *testing.T) {
	base := digestOf(t, digestBaseSrc)

	changedBody := digestOf(t, `
pipeline Release {
    input env: string
    var url = ""
    step Build { url = "http://" + env }
    step Ship  { log("shipping " + url) }
}
`)
	if changedBody == base {
		t.Fatal("a changed statement body did not change the digest")
	}

	extraStep := digestOf(t, `
pipeline Release {
    input env: string
    var url = ""
    step Build  { url = "https://" + env }
    step Verify { log("verify") }
    step Ship   { log("shipping " + url) }
}
`)
	if extraStep == base {
		t.Fatal("an added step did not change the digest")
	}
}

// Editing a *sibling* pipeline, or a test block, in the same file must not
// change a pipeline's digest — only its own body and the shared declarations
// it can reference count.
func TestDefinitionDigestIgnoresSiblingPipelinesAndTests(t *testing.T) {
	base := `
pipeline Release {
    var url = ""
    step Build { url = "x" }
}
pipeline Other {
    step A { log("v1") }
}
test t { describe d { are_equal(1, 1) } }
`
	edited := `
pipeline Release {
    var url = ""
    step Build { url = "x" }
}
pipeline Other {
    step A { log("v2 CHANGED") }
    step B { log("added") }
}
test t { describe d { are_equal(2, 2) } }
`
	if digestOfPipeline(t, base, "Release") != digestOfPipeline(t, edited, "Release") {
		t.Fatal("editing a sibling pipeline / test changed Release's digest")
	}
	// ...but the sibling's own digest does move.
	if digestOfPipeline(t, base, "Other") == digestOfPipeline(t, edited, "Other") {
		t.Fatal("Other's own digest should reflect its changed body")
	}
}

// Adding or editing an eval must not change the digest of the workflow it
// measures: a checkpoint taken before stays resumable.
func TestDefinitionDigestIgnoresEvals(t *testing.T) {
	base := `
workflow Release {
    step Build { log("x") }
}
`
	withEval := base + `
eval Quality {
    workflow: Release
    cases: [{ input: {} }]
    score: { ok: (c, run) -> run.ok }
}
`
	if digestOfPipeline(t, base, "Release") != digestOfPipeline(t, withEval, "Release") {
		t.Fatal("adding an eval changed Release's digest")
	}
}

// A shared declaration the pipeline can reference (an agent) is still in the
// digest.
func TestDefinitionDigestIncludesSharedDeclarations(t *testing.T) {
	base := `
agent Claude { command: "claude" args: ["-p"] }
pipeline Release {
    step Build { var r = Claude.run(prompt: "hi") }
}
`
	edited := `
agent Claude { command: "claude" args: ["-p", "--json"] }
pipeline Release {
    step Build { var r = Claude.run(prompt: "hi") }
}
`
	if digestOfPipeline(t, base, "Release") == digestOfPipeline(t, edited, "Release") {
		t.Fatal("changing a referenced agent did not change the pipeline digest")
	}
}

// A resume must be refused when the pipeline definition has changed shape
// since the checkpoint was written.
func TestResumeRefusesDefinitionDigestMismatch(t *testing.T) {
	root := t.TempDir()
	p := parsePipeline(t)

	runner := runtime.NewRunner(root).WithDefinition("digest-of-the-original")
	_, err := runner.Run(context.Background(), p, nil, func(_ context.Context, step string, ctx *runtime.RunContext) error {
		if step == "RefinementLoop" {
			return errSimulatedCrash
		}
		return nil
	}, false)
	if err == nil {
		t.Fatal("expected the simulated crash on the first run")
	}

	// Resume with a different definition digest → refused.
	changed := runtime.NewRunner(root).WithDefinition("digest-after-an-edit")
	_, err = changed.Run(context.Background(), p, nil, func(context.Context, string, *runtime.RunContext) error {
		return nil
	}, true)
	if !errors.Is(err, runtime.ErrCheckpointDefinitionMismatch) {
		t.Fatalf("want ErrCheckpointDefinitionMismatch, got %v", err)
	}

	// Resume with the matching digest → proceeds.
	same := runtime.NewRunner(root).WithDefinition("digest-of-the-original")
	res, err := same.Run(context.Background(), p, nil, func(context.Context, string, *runtime.RunContext) error {
		return nil
	}, true)
	if err != nil {
		t.Fatalf("matching-digest resume failed: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected Resumed=true for the matching-digest resume")
	}
}

// WithForceResume downgrades a definition-digest mismatch to a warning and
// lets the resume proceed.
func TestForceResumeOverridesDigestMismatch(t *testing.T) {
	root := t.TempDir()
	p := parsePipeline(t)

	runner := runtime.NewRunner(root).WithDefinition("original")
	if _, err := runner.Run(context.Background(), p, nil, func(_ context.Context, step string, ctx *runtime.RunContext) error {
		if step == "RefinementLoop" {
			return errSimulatedCrash
		}
		return nil
	}, false); err == nil {
		t.Fatal("expected the simulated crash on the first run")
	}

	var log strings.Builder
	forced := runtime.NewRunner(root).WithDefinition("edited").WithForceResume(true)
	forced.Out = &log
	res, err := forced.Run(context.Background(), p, nil, func(context.Context, string, *runtime.RunContext) error {
		return nil
	}, true)
	if err != nil {
		t.Fatalf("forced resume should proceed, got: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected Resumed=true under --force")
	}
	if !strings.Contains(log.String(), "changed pipeline definition") {
		t.Fatalf("expected a force warning on the output, got: %q", log.String())
	}
}

// The loop checkpoint carries the definition digest too: a --resume of an
// edited loop is refused at the LoopCheckpoint.Load, before any iteration —
// and --force downgrades it.
func TestLoopResumeChecksDefinitionDigest(t *testing.T) {
	root := t.TempDir()
	loopP := runtime.Pipeline{Name: "Cycle", Steps: []string{"Only"}, Loop: true}

	newLoop := func(digest string) *runtime.LoopRunner {
		lr := runtime.NewLoopRunner(root)
		lr.Runner.WithDefinition(digest)
		return lr
	}

	// Leg 1: pause on the 2nd iteration, written with digest "orig".
	calls := 0
	_, err := newLoop("orig").Run(context.Background(), loopP, nil,
		func(context.Context, string, *runtime.RunContext) error {
			calls++
			if calls == 2 {
				return &runtime.PauseSignal{Reason: "hold"}
			}
			return nil
		},
		func(map[string]any) (bool, error) { return false, nil }, false)
	if err != nil {
		t.Fatalf("leg1: %v", err)
	}

	// Resume with a different digest → refused.
	_, err = newLoop("edited").Run(context.Background(), loopP, nil,
		func(context.Context, string, *runtime.RunContext) error { return nil },
		func(map[string]any) (bool, error) { return true, nil }, true)
	if !errors.Is(err, runtime.ErrCheckpointDefinitionMismatch) {
		t.Fatalf("want ErrCheckpointDefinitionMismatch on loop resume, got %v", err)
	}

	// Resume with --force → warns and proceeds.
	var log strings.Builder
	lr := newLoop("edited")
	lr.Runner.WithForceResume(true)
	lr.Runner.Out = &log
	res, err := lr.Run(context.Background(), loopP, nil,
		func(context.Context, string, *runtime.RunContext) error { return nil },
		func(map[string]any) (bool, error) { return true, nil }, true)
	if err != nil {
		t.Fatalf("forced loop resume should proceed: %v", err)
	}
	if !res.Resumed || !strings.Contains(log.String(), "changed loop definition") {
		t.Fatalf("expected a forced resume with a warning; resumed=%v log=%q", res.Resumed, log.String())
	}
}

// A checkpoint written before the digest field existed (empty DefinitionDigest)
// still resumes — backward compatibility.
func TestResumeAllowsLegacyCheckpointWithoutDigest(t *testing.T) {
	root := t.TempDir()
	p := parsePipeline(t)

	if err := runtime.NewStore(root).Save(&runtime.Checkpoint{
		Pipeline:       p.Name,
		LastStep:       "AuditWithSkill",
		NextStep:       "RefinementLoop",
		CompletedSteps: []string{"AuditWithSkill"},
		Variables:      map[string]any{"x": "1"},
	}); err != nil {
		t.Fatal(err)
	}

	runner := runtime.NewRunner(root).WithDefinition("some-current-digest")
	res, err := runner.Run(context.Background(), p, nil, func(context.Context, string, *runtime.RunContext) error {
		return nil
	}, true)
	if err != nil {
		t.Fatalf("legacy checkpoint resume failed: %v", err)
	}
	if !res.Resumed {
		t.Fatal("expected a legacy checkpoint to resume")
	}
}

// TestDefinitionDigestUnchangedByOmitzeroFields pins the digest of a program
// that uses none of the `digest:"omitzero"` AST fields (a typed signature,
// an optional shape field) to the value builds before those fields existed
// stamped, so upgrading mhl doesn't strand in-flight checkpoints behind a
// definition_mismatch. If this fails, a new AST field changed every
// program's digest — tag it `digest:"omitzero"`.
func TestDefinitionDigestUnchangedByOmitzeroFields(t *testing.T) {
	src := "type T = { a: string }\npipeline P {\n input x: string\n step S { log(x) }\n}\n"
	const want = "96013d89ba34542d56d8eec6f5c5c371bc58782fb8d5eff91e38c7593f3f1556"
	if got := digestOfPipeline(t, src, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-signature value)", got, want)
	}

	typed := "type T = { a: string }\npipeline P(req: T) {\n step S { log(req.a) }\n}\n"
	optional := "type T = { a?: string }\npipeline P(req: T) {\n step S { log(req.a) }\n}\n"
	if digestOfPipeline(t, typed, "P") == digestOfPipeline(t, optional, "P") {
		t.Fatal("a set omitzero field must still count toward the digest")
	}
}

// Agent.Inputs and Expr.Spread (v1.9) are omitzero: an agent without inputs
// and arrays without a spread hash exactly as before they existed (the
// pinned value was computed by the build preceding them), while using either
// does change the digest.
func TestDefinitionDigestUnchangedByAgentInputsAndSpread(t *testing.T) {
	src := "agent A {\n command: \"sh\"\n args: [\"-c\", \"echo ${prompt}\", \"x\"]\n retry: { max_attempts: 2 }\n}\npipeline P {\n step S { var xs = [1, [2, 3]]\n log(A.run(prompt: \"p\")) }\n}\n"
	const want = "d61b425c14cbb622b2a3357f6c6810dacd965618984aadc8956e195142fea957"
	if got := digestOfPipeline(t, src, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-inputs/spread value)", got, want)
	}
	withInput := strings.Replace(src, "agent A {\n", "agent A {\n input m: string = \"\"\n", 1)
	withSpread := strings.Replace(src, "[1, [2, 3]]", "[1, ...[2, 3]]", 1)
	for name, variant := range map[string]string{"input": withInput, "spread": withSpread} {
		if digestOfPipeline(t, variant, "P") == want {
			t.Errorf("using %s must change the digest", name)
		}
	}
}

// Shorthand object fields and named arguments are expanded by the parser,
// so they hash exactly like the long form they abbreviate.
func TestDefinitionDigestShorthandEqualsLongForm(t *testing.T) {
	long := "pipeline P {\n input a: string\n step S { var o = {a: a, n: 1}\n log(o, a: a) }\n}\n"
	short := "pipeline P {\n input a: string\n step S { var o = {a, n: 1}\n log(o, a:) }\n}\n"
	if digestOfPipeline(t, long, "P") != digestOfPipeline(t, short, "P") {
		t.Fatal("shorthand must not change DefinitionDigest")
	}
}

// A schema's file content is part of the definition, but where the checkout
// lives (ast.Schema.Path) is not: moving a project keeps its checkpoints.
func TestDefinitionDigestSchemaContentNotPath(t *testing.T) {
	src := "schema S from \"s.json\"\npipeline P {\n step A { log(S.content) }\n}\n"
	digest := func(dir, content string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "s.json"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		prog, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := prog.Decls[0].Schema.Load(dir); err != nil {
			t.Fatal(err)
		}
		return runtime.DefinitionDigest(prog, "P")
	}
	a := digest(t.TempDir(), `{"type": "object"}`)
	if b := digest(t.TempDir(), `{"type": "object"}`); a != b {
		t.Fatal("the schema file's location must not change the digest")
	}
	if c := digest(t.TempDir(), `{"type": "string"}`); a == c {
		t.Fatal("a change to the schema's content must change the digest")
	}
}

// A workflow alias's digest covers its target (whose steps it runs) and its
// own bound values, and not a sibling alias.
func TestDefinitionDigestOfWorkflowAlias(t *testing.T) {
	base := "workflow Flow {\n input level: string\n step A { log(level) }\n}\nworkflow D = Flow with { level: \"d\" }\nworkflow E = Flow with { level: \"e\" }\n"
	d := digestOfPipeline(t, base, "D")
	if d == digestOfPipeline(t, base, "E") {
		t.Fatal("two aliases binding different values must not share a digest")
	}
	if d != digestOfPipeline(t, strings.Replace(base, `level: "e"`, `level: "x"`, 1), "D") {
		t.Fatal("editing a sibling alias must not change this alias's digest")
	}
	if d == digestOfPipeline(t, strings.Replace(base, "log(level)", "log(level + \"!\")", 1), "D") {
		t.Fatal("editing the target's steps must change the alias's digest")
	}
}

// An `extension` declaration without `from "<id>"` hashes exactly as it did
// before the clause existed (ast.Extension.Provider is omitzero), so existing
// checkpoints stay resumable; naming a provider is a definition change.
func TestDefinitionDigestExtensionProvider(t *testing.T) {
	plain := "extension data D { url: \"x\" }\npipeline P {\n step S { log(D.get(\"k\")) }\n}\n"
	const want = "2d71f256b67b92f0f24ebab99bd886362490ee9bca442f5c135306d5728f7dd2"
	if got := digestOfPipeline(t, plain, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-`from` value)", got, want)
	}
	withFrom := "extension data D from \"mhl.data.redis\" { url: \"x\" }\npipeline P {\n step S { log(D.get(\"k\")) }\n}\n"
	if digestOfPipeline(t, withFrom, "P") == want {
		t.Fatal("a `from` provider must count toward the digest")
	}
}

// A fragment's header stage (v1.12) tags its members with the stage
// (omitzero): a program without one hashes exactly as before stages
// existed, while putting the steps in one does change it.
func TestDefinitionDigestUnchangedByStages(t *testing.T) {
	src := "type T = { a: string }\npipeline P {\n input x: string\n step S { log(x) }\n}\n"
	const want = "96013d89ba34542d56d8eec6f5c5c371bc58782fb8d5eff91e38c7593f3f1556"
	if got := digestOfPipeline(t, src, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-stage value)", got, want)
	}
	staged := "type T = { a: string }\npartial pipeline P stage One {\n input x: string\n entry step S { log(x) }\n}\n"
	plain := "type T = { a: string }\npartial pipeline P {\n input x: string\n entry step S { log(x) }\n}\n"
	if digestOfPipeline(t, staged, "P") == digestOfPipeline(t, plain, "P") {
		t.Fatal("putting a fragment in a stage must change the digest")
	}
}

// Prompt.Variants (prompt variants) is omitzero, and the parser moves a
// variant body's default arm into Body/Source: prompts without `for` arms
// hash exactly as before variants existed (the pinned value was computed by
// the build preceding them), a body that declares only a default hashes like
// the plain form, and adding or changing a `for` arm changes the digest.
func TestDefinitionDigestUnchangedByPromptVariants(t *testing.T) {
	src := "prompt Inline(name: string) { \"hello ${name}\" }\nprompt Multi(a: string, b: string = \"x\") {\n \"\"\"\n ${a} and ${b}\n \"\"\"\n}\nprompt File(a: string) from \"f.prompt.md\"\npipeline P {\n step S { log(Inline(name: \"n\") + Multi(a: \"a\") + File(a: \"z\")) }\n}\n"
	const want = "2880cc1adf90dd27de539ba2984cdf6c1b811490ddf510792645285be30b1ee6"
	if got := digestOfPipeline(t, src, "P"); got != want {
		t.Fatalf("digest = %s, want %s (the pre-variants value)", got, want)
	}
	defaultOnly := strings.Replace(src, "{ \"hello ${name}\" }", "{ default { \"hello ${name}\" } }", 1)
	defaultOnly = strings.Replace(defaultOnly, "from \"f.prompt.md\"", "{ default from \"f.prompt.md\" }", 1)
	if got := digestOfPipeline(t, defaultOnly, "P"); got != want {
		t.Fatalf("a default-only variant body must hash like the plain form: %s", got)
	}
	withArm := strings.Replace(src, "from \"f.prompt.md\"", "{ default from \"f.prompt.md\" for \"claude/*\" { \"c\" } }", 1)
	otherArm := strings.Replace(withArm, "{ \"c\" }", "{ \"d\" }", 1)
	a, b := digestOfPipeline(t, withArm, "P"), digestOfPipeline(t, otherArm, "P")
	if a == want || b == want || a == b {
		t.Fatal("adding or changing a `for` arm must change the digest")
	}
}

// A lifecycle hook written `on step_end(step) { ... }` hashes exactly like
// `step_end: (step) -> { ... }`, so rewriting a hook from one spelling to the
// other keeps a stopped run resumable.
func TestDefinitionDigestSameForBothHookSpellings(t *testing.T) {
	digest := func(src string) string {
		t.Helper()
		prog, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		return runtime.DefinitionDigest(prog, "P")
	}
	old := digest("workflow P {\n    step_end: (step) -> { log(step.step) }\n    step One { }\n}")
	on := digest("workflow P {\n    on step_end(step) { log(step.step) }\n    step One { }\n}")
	if old != on {
		t.Errorf("digest changed between spellings: %s vs %s", old, on)
	}
}
