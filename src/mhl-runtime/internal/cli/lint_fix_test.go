package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

const lintFixSource = `workflow W {
    description: "Does the thing."
    step_end: (step) -> { log(step.step) }
    step S { log("s") }
}
`

// `mhl lint --fix --dry-run` lists the rewrites and writes nothing; `--fix`
// writes them, keeps the file's mode, names a workflow whose definition
// changed, and then lints the result.
func TestLintFix(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.mh")
	if err := os.WriteFile(path, []byte(lintFixSource), 0o640); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := cli.Run([]string{"lint", "--fix", "--dry-run", dir}, &out); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	for _, want := range []string{"would fix: workflow \"W\": `step_end: (...) -> ...` → `on step_end(step) { ... }`", "2 rewrite(s) in 1 file(s) would be made; nothing was written."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output missing %q:\n%s", want, out.String())
		}
	}
	if got, _ := os.ReadFile(path); string(got) != lintFixSource {
		t.Fatalf("dry run wrote the file:\n%s", got)
	}

	out.Reset()
	if err := cli.Run([]string{"lint", "--fix", dir}, &out); err != nil {
		t.Fatalf("fix: %v\n%s", err, out.String())
	}
	want := `/// Does the thing.
workflow W {
    on step_end(step) { log(step.step) }
    step S { log("s") }
}
`
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("fixed file:\n%s", got)
	}
	for _, want := range []string{"2 rewrite(s) made in 1 file(s).", `note: the definition of "W" changes`, "No problems found."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("fix output missing %q:\n%s", want, out.String())
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, %v; want 0640", info.Mode().Perm(), err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("a temporary file was left: %v", entries)
	}

	out.Reset()
	if err := cli.Run([]string{"lint", "--fix", dir}, &out); err != nil || !strings.Contains(out.String(), "Nothing to fix.") {
		t.Errorf("second fix: %v\n%s", err, out.String())
	}
}

// A hook rewrite alone keeps the workflow's definition digest, so nothing
// is said about resuming.
func TestLintFixHookKeepsTheDefinition(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.mh")
	src := "workflow W {\n    step_end: (step) -> { log(step.step) }\n    step S { log(\"s\") }\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.Run([]string{"lint", "--fix", dir}, &out); err != nil {
		t.Fatalf("fix: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "note:") || !strings.Contains(out.String(), "1 rewrite(s) made") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestLintFlagErrors(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run([]string{"lint", "--dry-run", t.TempDir()}, &out); err == nil || !strings.Contains(err.Error(), "--dry-run goes with --fix") {
		t.Errorf("--dry-run alone: %v", err)
	}
	if err := cli.Run([]string{"lint", "--fixx"}, &out); err == nil || !strings.Contains(err.Error(), "unknown flag --fixx") {
		t.Errorf("unknown flag: %v", err)
	}
}
