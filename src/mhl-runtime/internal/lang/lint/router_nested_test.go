package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

func TestRouterAsTarget(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string // each must appear in one finding; none = clean
	}{
		{"a router lists a router", `
agent Billing { command: "claude" }
agent Refunds { command: "claude" }
agent Support { command: "claude" }

router Money {
    description: "Invoices and refunds"
    agents: [Billing, Refunds]
    on select(prompt) { return nameof(Billing) }
}

router Frontdesk {
    agents: [Money, Support]
    on select(prompt) { return nameof(Money) }
}

pipeline P { step S { log(Frontdesk.run(prompt: "x")) } }
`, nil},
		{"a router is a fallback", `
agent Primary { command: "claude" fallback: [Backup] }
agent A { command: "claude" }
agent B { command: "claude" }

router Backup {
    agents: [A, B]
    on select(prompt) { return nameof(A) }
}

pipeline P { step S { log(Primary.run(prompt: "x")) } }
`, nil},
		{"a cycle", `
agent A { command: "claude" }

router One {
    agents: [A, Two]
    on select(prompt) { return nameof(A) }
}

router Two {
    agents: [One]
    on select(prompt) { return nameof(One) }
}
`, []string{`router "One" routes back to itself (One -> Two -> One)`, `router "Two" routes back to itself (Two -> One -> Two)`}},
		{"itself", `
agent A { command: "claude" }

router One {
    agents: [A, One]
    on select(prompt) { return nameof(A) }
}
`, []string{`router "One" routes back to itself (One -> One)`}},
		{"inputs reach the leaves", `
agent Billing { input tier: string command: "claude" }
agent Refunds { input tier: string command: "claude" }

router Money {
    agents: [Billing, Refunds]
    on select(prompt) { return nameof(Billing) }
}

router Frontdesk {
    agents: [Money]
    on select(prompt) { return nameof(Money) }
}

pipeline P { step S { log(Frontdesk.run(prompt: "x")) } }
`, []string{`Frontdesk.run: missing required input "tier"`}},
		{"a router fallback must take the inputs", `
agent Primary { input repo: string command: "claude" fallback: [Backup] }
agent A { input repo: string command: "claude" }
agent B { command: "claude" }

router Backup {
    agents: [A, B]
    on select(prompt) { return nameof(A) }
}
`, []string{`fallback "B (through router Backup)" does not declare input "repo"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, tc.src)
			findings := lint.File(main)
			if len(findings) != len(tc.want) {
				t.Fatalf("expected %d finding(s), got %+v", len(tc.want), findings)
			}
			for _, want := range tc.want {
				found := false
				for _, f := range findings {
					found = found || strings.Contains(f.Message, want)
				}
				if !found {
					t.Errorf("no finding contains %q in %+v", want, findings)
				}
			}
		})
	}
}
