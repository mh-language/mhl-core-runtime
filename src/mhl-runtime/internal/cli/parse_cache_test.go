package cli_test

import (
	"bytes"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// `mhl run` records the entry file and each module it imports, runs the same
// from its records, and sees an edit at once: the edited file is another
// record, which replaces the file's old one.
func TestRunThroughTheParseCache(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the parse cache is off on " + runtime.GOOS)
	}
	cache := t.TempDir()
	t.Setenv(parser.CacheEnv, cache)
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, "lib.mh", `export prompt Greeting(name: string) { "hello ${name}" }`)
	main := `import {Greeting} from "lib.mh"

tool Shout {
    loud(s: string): string { return s.to_upper() }
}

workflow Greet {
    input name: string = "ada"
    var said = ""

    on step_end(step) {
        log("after ${step.step}")
    }

    step Say {
        said = Shout.loud(Greeting(name: name))
        log("said=${said}")
    }
}
`
	writeFile(t, "main.mh", main)
	records := func() []string {
		m, _ := filepath.Glob(filepath.Join(cache, "*.json"))
		return m
	}
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := cli.Run([]string{"run", "main.mh", "--state-dir", t.TempDir()}, &out); err != nil {
			t.Fatalf("run: %v\n%s", err, out.String())
		}
		return out.String()
	}
	// Session ids differ between runs; the rest must not.
	strip := func(s string) string {
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if !strings.HasPrefix(l, "session:") {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n")
	}

	first := run()
	if !strings.Contains(first, "said=HELLO ADA") || !strings.Contains(first, "after Say") {
		t.Fatalf("first run:\n%s", first)
	}
	if r := records(); len(r) != 2 {
		t.Fatalf("records %v, want main.mh's and lib.mh's", r)
	}
	if second := run(); strip(second) != strip(first) {
		t.Fatalf("run from the records:\n%s\nwant:\n%s", second, first)
	}

	writeFile(t, "main.mh", strings.Replace(main, `"ada"`, `"grace"`, 1))
	if edited := run(); !strings.Contains(edited, "said=HELLO GRACE") {
		t.Fatalf("run after an edit:\n%s", edited)
	}
	if r := records(); len(r) != 2 {
		t.Fatalf("records after an edit %v, want one per file", r)
	}
}
