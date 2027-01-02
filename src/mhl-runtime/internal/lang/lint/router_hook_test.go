package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

const routerHookAgents = `
agent Billing { input tier: string = "free" command: "claude" }
agent Support { input tier: string = "free" command: "claude" }
`

func TestRouterHooks(t *testing.T) {
	cases := []struct {
		name, router, step string
		want               string // "" = no finding
		severity           lint.Severity
	}{
		{"on select", `on select(prompt) { return nameof(Billing) }`, `log(Frontdesk.run(prompt: "x"))`, "", ""},
		{"with the call", `on select(prompt, call) { if (call.inputs.tier == "gold") return nameof(Billing) }
    decider: Support`, `log(Frontdesk.run(prompt: "x", tier: "gold"))`, "", ""},
		{"no parameter", `on select { return nameof(Billing) }`, `log(Frontdesk.run(prompt: "x"))`, "", ""},
		{"spawn", `on select(prompt) { return nameof(Billing) }`, `spawn a = Frontdesk.run(prompt: "x")
        spawn b = Frontdesk.run(prompt: "y")
        wait a, b timeout 5s`, "", ""},
		{"delegate", `on select(prompt) { return nameof(Billing) }`, `log(Frontdesk.delegate(prompt: "x"))`,
			"`Frontdesk.delegate(...)` is deprecated — a router is called like an agent: `Frontdesk.run(...)`", lint.SeverityWarning},
		{"property spelling", `select: (prompt) -> nameof(Billing)`, `log(Frontdesk.run(prompt: "x"))`,
			"`select: (prompt) -> { ... }` is deprecated — write the hook as an event handler: `on select(prompt) { ... }`", lint.SeverityWarning},
		{"unknown event", `on select(prompt) { return nameof(Billing) }
    on decide(prompt) { return 1 }`, `log(Frontdesk.run(prompt: "x"))`, "`on decide`: not a router event", lint.SeverityError},
		{"twice", `on select(prompt) { return nameof(Billing) }
    on select(prompt) { return nameof(Support) }`, `log(Frontdesk.run(prompt: "x"))`, "select is declared twice", lint.SeverityError},
		{"three parameters", `on select(prompt, call, more) { return nameof(Billing) }`, `log(Frontdesk.run(prompt: "x"))`,
			"got 3 parameters", lint.SeverityError},
		{"typo in nameof", `on select(prompt) { return nameof(Biling) }`, `log(Frontdesk.run(prompt: "x"))`,
			`"Biling" is not a declared name`, lint.SeverityError},
		{"run without prompt", `on select(prompt) { return nameof(Billing) }`, `var x = Frontdesk.run(tier: "gold")`,
			"Frontdesk.run requires a non-empty prompt", lint.SeverityError},
		{"decide", `on select(prompt) { return nameof(Billing) }`, `var d = Frontdesk.decide(prompt: "x")
        log(d.agent, d.by)`, "", ""},
		{"decide without prompt", `on select(prompt) { return nameof(Billing) }`, `var d = Frontdesk.decide()`,
			"Frontdesk.decide requires a non-empty prompt", lint.SeverityError},
		{"run with unknown argument", `on select(prompt) { return nameof(Billing) }`, `log(Frontdesk.run(prompt: "x", model: "m"))`,
			`Frontdesk.run: unknown argument "model"`, lint.SeverityError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, routerHookAgents+`
router Frontdesk {
    agents: [Billing, Support]
    `+tc.router+`
}

pipeline P {
    step S {
        `+tc.step+`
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
			sev := findings[0].Severity
			if (sev == lint.SeverityWarning) != (tc.severity == lint.SeverityWarning) {
				t.Errorf("severity = %q, want %q", sev, tc.severity)
			}
		})
	}
}
