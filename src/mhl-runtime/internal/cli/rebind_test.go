package cli_test

import (
	"strings"
	"testing"
)

// TestRunRefusesARebinding: `mhl run` refuses a workflow declaring one
// pipeline-level name twice (runtime.FindPipeline), whether it runs itself
// or through an alias, rather than letting one declaration silently replace
// the other.
func TestRunRefusesARebinding(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"var twice", `
workflow W {
    var v = 1
    var v = 2
    step S { log(v) }
}
`, `workflow "W": var "v" is declared twice`},
		{"var and input", `
workflow W {
    input n: number = 1
    var n = 5
    step S { log(n) }
}
`, `workflow "W": var "n" has the name of input "n"`},
		{"through an alias", `
workflow Pub = W

internal workflow W {
    var v = 1
    const v = 2
    step S { log(v) }
}
`, `workflow "W": const "v" has the name of var "v"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := run(t, c.src)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("expected an error containing %q, got %v (output %q)", c.want, err, out)
			}
		})
	}
}

// TestRunRefusesARebindingAcrossFragments: the case that used to resolve by
// import order — the same var in two fragments — no longer runs.
func TestRunRefusesARebindingAcrossFragments(t *testing.T) {
	run := runJSONFiles(t, map[string]string{
		"main.mh": `
import "gen.mh"

partial workflow W {
    var status = "running"
    output: {status}
    entry step Load { goto Generate }
}
`,
		"gen.mh": `
partial workflow W {
    var status = "dup"
    step Generate { complete() }
}
`,
	})
	obj, err := run("main.mh")
	if err == nil || !strings.Contains(err.Error(), `var "status" is declared twice`) {
		t.Fatalf("expected the rebinding error, got %v (%v)", err, obj)
	}
}
