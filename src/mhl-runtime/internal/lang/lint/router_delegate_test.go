package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// A `.delegate(...)` call against a router that was never declared is a
// finding, mirroring TestCheckAgentNotFound.
func TestCheckRouterNotFound(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	write(t, main, `
pipeline P {
    step S {
        var response = Ghost.delegate(prompt: "hi")
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %+v", len(findings), findings)
	}
	if !strings.Contains(findings[0].Message, `router "Ghost" not found`) {
		t.Errorf("unexpected message: %q", findings[0].Message)
	}
}

// `.delegate(...)` requires a non-empty `prompt:` argument, mirroring the
// equivalent `.run(...)` check — besides the warning that the name is
// deprecated.
func TestCheckRouterDelegateRequiresPrompt(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	write(t, main, `
agent Billing { command: "claude" }

router Frontdesk {
    agents: [Billing]
    on select(prompt) { return "Billing" }
}

pipeline P {
    step S {
        var response = Frontdesk.delegate()
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d: %+v", len(findings), findings)
	}
	if !strings.Contains(findings[0].Message, `Frontdesk.delegate requires a non-empty prompt`) {
		t.Errorf("unexpected message: %q", findings[0].Message)
	}
	if findings[1].Severity != lint.SeverityWarning || !strings.Contains(findings[1].Message, "is deprecated") {
		t.Errorf("want the deprecation warning, got %+v", findings[1])
	}
}

// A well-formed `.delegate(...)` call against a fully declared router
// produces only the warning that `.run(...)` is the name to write.
func TestCheckRouterDelegateCallIsClean(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.mh")
	write(t, main, `
agent Billing { command: "claude" }

router Frontdesk {
    agents: [Billing]
    on select(prompt) { return "Billing" }
}

pipeline P {
    step S {
        var response = Frontdesk.delegate(prompt: "hi")
    }
}
`)
	findings := lint.File(main)
	if len(findings) != 1 || findings[0].Severity != lint.SeverityWarning ||
		!strings.Contains(findings[0].Message, "`Frontdesk.delegate(...)` is deprecated — a router is called like an agent: `Frontdesk.run(...)`") {
		t.Fatalf("expected only the deprecation warning, got %+v", findings)
	}
}
