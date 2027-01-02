package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// An agent's hooks are event handlers — `on before { ... }`, `on
// system_prompt(skills, prompt) { ... }`, `on after(result) { ... }` — in a
// declared agent and in an inline one; the property spelling still works,
// with a warning.
func TestAgentHooks(t *testing.T) {
	cases := []struct {
		name, body string
		want       string // "" = no finding
		severity   lint.Severity
	}{
		{"on before and after", `on before { return { who: "x" } }
    on after(result) { return result.trim() }`, "", ""},
		{"after names its parameter", `on after(reply) { return reply.trim() }`, "", ""},
		{"after without a parameter reads result", `on after { return result.trim() }`, "", ""},
		{"inline agent", `fallback: [agent { command: "echo" on after(result) { return result.trim() } }]`, "", ""},
		{"before property", `before: () -> { return { who: "x" } }`,
			"`before: (...) -> { ... }` is deprecated — write the hook as an event handler: `on before { ... }`", lint.SeverityWarning},
		{"after property", `after: () -> { return result.trim() }`,
			"`after: (...) -> { ... }` is deprecated — write the hook as an event handler: `on after(result) { ... }`", lint.SeverityWarning},
		{"before with a parameter", `on before(tools) { return {} }`, "before takes no parameters", lint.SeverityError},
		{"after with two parameters", `on after(a, b) { return a }`, "after takes at most 1 parameter (result)", lint.SeverityError},
		{"unknown event", `on finish { log("x") }`, "`on finish`: not an agent event — the events are before, system_prompt, after", lint.SeverityError},
		{"twice", `on after(result) { return result }
    on after(result) { return result.trim() }`, "after is handled twice", lint.SeverityError},
		{"inline agent, unknown event", `fallback: [agent { command: "echo" on finish { log("x") } }]`, "`on finish`: not an agent event", lint.SeverityError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, `
agent Echo {
    command: "echo"
    args: ["${prompt}"]
    `+tc.body+`
}

pipeline P {
    step S {
        log(Echo.run(prompt: "hi"))
    }
}
`)
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("expected one finding containing %q, got %+v", tc.want, findings)
			}
			if sev := findings[0].Severity; (sev == lint.SeverityWarning) != (tc.severity == lint.SeverityWarning) {
				t.Errorf("severity = %q, want %q", sev, tc.severity)
			}
		})
	}
}

// system_prompt is an event too, with its two parameters.
func TestAgentSystemPromptHook(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "SKILL.md"), "---\nname: review\ndescription: reviews code\n---\nBe strict.\n")
	for name, tc := range map[string]struct{ hook, want string }{
		"on":         {`on system_prompt(skills, prompt) { return skills[0].content + prompt }`, ""},
		"property":   {`system_prompt: (skills, prompt) -> skills[0].content + prompt`, "is deprecated — write the hook as an event handler: `on system_prompt(skills, prompt) { ... }`"},
		"one param":  {`on system_prompt(prompt) { return prompt }`, "system_prompt takes exactly 2 parameters (skills, prompt)"},
		"no handler": {``, "declares skills but no system_prompt to receive them — add `on system_prompt(skills, prompt) { ... }`"},
	} {
		t.Run(name, func(t *testing.T) {
			main := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".mh")
			write(t, main, `
skill Review from "./SKILL.md"

agent Echo {
    command: "echo"
    args: ["${prompt}"]
    skills: [Review]
    `+tc.hook+`
}

pipeline P {
    step S {
        log(Echo.run(prompt: "hi", skills: [Review]))
    }
}
`)
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("expected one finding containing %q, got %+v", tc.want, findings)
			}
		})
	}
}
