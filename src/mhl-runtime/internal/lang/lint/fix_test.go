package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// Fix rewrites each deprecated spelling into the current one, touching only
// that text: comments, layout and everything else stay as written.
func TestFixRewritesDeprecatedSpellings(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"agent hooks", `agent A {
    command: "echo"
    // fetch first
    before: () -> {
        return { who: "x" } // kept
    }
    after: () -> result.trim()
    fallback: [agent { command: "echo" after: () -> { log(result) } }]
}
`, `agent A {
    command: "echo"
    // fetch first
    on before {
        return { who: "x" } // kept
    }
    on after(result) { return result.trim() }
    fallback: [agent { command: "echo" on after(result) { log(result) } }]
}
`},
		{"system_prompt and select", `agent A {
    command: "echo"
    system_prompt: (skills, prompt) -> prompt
}

router R {
    agents: [A]
    select: (prompt, call) -> {
        return nameof(A)
    }
}
`, `agent A {
    command: "echo"
    on system_prompt(skills, prompt) { return prompt }
}

router R {
    agents: [A]
    on select(prompt, call) {
        return nameof(A)
    }
}
`},
		{"workflow hooks, description and checkpoint", `// the entry point
export workflow W {
    description: "Does the thing.

Read-only."
    checkpoint: { ttl: 7d }
    step_end: (step) -> { log(step.step) }
    session_end: (_) -> log("done")
    step S { log("s") }
}
`, `// the entry point
/// Does the thing.
///
/// Read-only.
export workflow W {
    on step_end(step) { log(step.step) }
    on session_end(_) { return log("done") }
    step S { log("s") }
}
`},
		{"descriptions of agents and routers", `agent A { command: "echo" description: "Answers" }

    router R {
        description: "Front desk"
        agents: [A]
        on select(prompt) { return nameof(A) }
    }
`, `/// Answers
agent A { command: "echo" }

    /// Front desk
    router R {
        agents: [A]
        on select(prompt) { return nameof(A) }
    }
`},
		{"delegate and wait", `agent A { command: "echo" }

router R {
    agents: [A]
    on select(prompt) { return nameof(A) }
}

workflow W {
    step S {
        spawn a = R.delegate(prompt: "x")
        wait a timeout: 30s on_error: "collect"
        var other = { delegate: 1 }
        log(R.delegate(prompt: "R.delegate(stays in a string)"), other.delegate)
        log(fs.list("."), other.fs)
    }
}

test T {
    describe names {
        not_equal(1, 2)
        are_not_equal(1, 2)
    }
}
`, `agent A { command: "echo" }

router R {
    agents: [A]
    on select(prompt) { return nameof(A) }
}

workflow W {
    step S {
        spawn a = R.run(prompt: "x")
        wait a timeout 30s collect
        var other = { delegate: 1 }
        log(R.run(prompt: "R.delegate(stays in a string)"), other.delegate)
        log(dir.list("."), other.fs)
    }
}

test T {
    describe names {
        are_not_equal(1, 2)
        are_not_equal(1, 2)
    }
}
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.mh")
			got, rewrites, err := lint.Fix(path, tc.src)
			if err != nil {
				t.Fatalf("Fix: %v", err)
			}
			if got != tc.want {
				t.Fatalf("rewritten source:\n%s\nwant:\n%s\n(rewrites: %+v)", got, tc.want, rewrites)
			}
			for _, f := range lint.Source(path, got) {
				if strings.Contains(f.Message, "deprecated") {
					t.Errorf("a deprecation is left: %s", f.Message)
				}
			}
			// Fixing what is fixed changes nothing.
			again, rewrites, err := lint.Fix(path, got)
			if err != nil || again != got || len(rewrites) != 0 {
				t.Errorf("second Fix: changed=%v rewrites=%+v err=%v", again != got, rewrites, err)
			}
		})
	}
}

// Fix leaves alone what it cannot rewrite word for word, and says why.
func TestFixSkips(t *testing.T) {
	cases := []struct{ name, src, why string }{
		{"after declares result", `agent A { command: "echo" after: () -> { var result = "x" return result } }`,
			"`after:` declares its own `result`"},
		{"both doc and description", "/// One\nagent A { command: \"echo\" description: \"Two\" }",
			"it has `///` lines and `description:`"},
		{"description with a single line break", "workflow W {\n    description: \"one\ntwo\"\n    step S { log(1) }\n}",
			"cannot be written as `///` lines word for word"},
		{"hook held in a variable", "workflow W {\n    step_end: handler\n    step S { log(1) }\n}",
			"is not written as a lambda literal"},
		{"repeat", "loop workflow W {\n    repeat: { max_iterations: 2 }\n    step S { log(1) }\n}", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, rewrites, err := lint.Fix(filepath.Join(t.TempDir(), "main.mh"), tc.src)
			if err != nil {
				t.Fatalf("Fix: %v", err)
			}
			if got != tc.src {
				t.Fatalf("source changed:\n%s", got)
			}
			if tc.why == "" {
				if len(rewrites) != 0 {
					t.Fatalf("expected nothing reported, got %+v", rewrites)
				}
				return
			}
			if len(rewrites) != 1 || !rewrites[0].Skipped || !strings.Contains(rewrites[0].Message, tc.why) {
				t.Fatalf("expected one skip containing %q, got %+v", tc.why, rewrites)
			}
		})
	}
}

// A router imported from another file is known to be one.
func TestFixDelegateOfImportedRouter(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "desk.mh"), `
agent A { command: "echo" }

export router Desk {
    agents: [A]
    on select(prompt) { return nameof(A) }
}
`)
	src := `import { Desk as Front } from "./desk.mh"

tool Other {
    delegate(x: string): string -> x
}

workflow W {
    step S {
        log(Front.delegate(prompt: "x"), Other.delegate("y"))
    }
}
`
	got, _, err := lint.Fix(filepath.Join(dir, "main.mh"), src)
	if err != nil {
		t.Fatalf("Fix: %v", err)
	}
	if want := strings.Replace(src, "Front.delegate(", "Front.run(", 1); got != want {
		t.Fatalf("rewritten source:\n%s", got)
	}
}
