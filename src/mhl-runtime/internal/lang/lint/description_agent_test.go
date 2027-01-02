package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// An agent's and a router's description is the `///` block above it; the
// `description:` property still works, with a warning that shows the comment
// to write — or, when the comment is already there, says to remove the
// property.
func TestAgentAndRouterDescriptions(t *testing.T) {
	for name, tc := range map[string]struct{ agent, router, want string }{
		"doc comments": {"/// Invoices and refunds\nagent Billing { command: \"echo\" }", "/// Everything about money\nrouter Money {", ""},
		"agent property": {`agent Billing { command: "echo" description: "Invoices and refunds" }`, "router Money {",
			"agent \"Billing\": `description: \"...\"` is deprecated — write it as `///` lines right above the declaration: `/// Invoices and refunds` above `agent Billing`"},
		"router property": {`agent Billing { command: "echo" }`, "router Money {\n    description: \"Everything about money\"",
			"router \"Money\": `description: \"...\"` is deprecated — write it as `///` lines right above the declaration: `/// Everything about money` above `router Money`"},
		"both": {"/// A comment\nagent Billing { command: \"echo\" description: \"Invoices and refunds\" }", "router Money {",
			"agent \"Billing\": `description: \"...\"` is deprecated — remove it: the `///` lines above the declaration are then its description"},
	} {
		t.Run(name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, tc.agent+"\n\n"+tc.router+`
    agents: [Billing]
    on select(prompt) { return nameof(Billing) }
}
`)
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Severity != lint.SeverityWarning || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("expected one warning containing %q, got %+v", tc.want, findings)
			}
		})
	}
}
