package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

// TestInitScaffoldsAnImmediatelyRunnableProject proves `mhl init` writes a
// main.mh that `mhl lint`, `mhl run` and `mhl test` accept with no further edits —
// the scaffold's own "echo" agent needs no external binary or credential.
func TestInitScaffoldsAnImmediatelyRunnableProject(t *testing.T) {
	dir := t.TempDir()

	var initBuf bytes.Buffer
	if err := cli.Run([]string{"init", dir}, &initBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	path := filepath.Join(dir, "main.mh")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}

	var lintBuf bytes.Buffer
	if err := cli.Run([]string{"lint", dir}, &lintBuf); err != nil {
		t.Fatalf("lint: %v\n%s", err, lintBuf.String())
	}

	var runBuf bytes.Buffer
	if err := cli.Run([]string{"run", path, "--input", "name=World"}, &runBuf); err != nil {
		t.Fatalf("run: %v\n%s", err, runBuf.String())
	}

	var testBuf bytes.Buffer
	if err := cli.Run([]string{"test", path}, &testBuf); err != nil {
		t.Fatalf("test: %v\n%s", err, testBuf.String())
	}
}

// TestInitWritesTheProjectLayout proves `mhl init` writes, next to main.mh,
// the mhlproj.json version record, the mhl skills under .mhl/skills, an
// AGENTS.md pointing at them and a .gitignore keeping run state out of git.
func TestInitWritesTheProjectLayout(t *testing.T) {
	dir := t.TempDir()

	var out bytes.Buffer
	if err := cli.Run([]string{"init", dir}, &out); err != nil {
		t.Fatalf("init: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "mhlproj.json"))
	if err != nil {
		t.Fatalf("reading mhlproj.json: %v", err)
	}
	var proj struct {
		MHL    string `json:"mhl"`
		Skills string `json:"skills"`
	}
	if err := json.Unmarshal(raw, &proj); err != nil {
		t.Fatalf("mhlproj.json is not JSON: %v\n%s", err, raw)
	}
	// mhlproj.json records the version without the "v" `git describe` adds.
	want := strings.TrimPrefix(cli.Version, "v")
	if proj.MHL != want || proj.Skills != want {
		t.Errorf("mhlproj.json = %+v, want mhl and skills %q", proj, want)
	}

	for _, skill := range []string{"mhl-guidelines", "mhl-language", "mhl-style", "mhl-workflows", "mhl-agents", "mhl-tools", "mhl-testing", "mhl-serving"} {
		if _, err := os.Stat(filepath.Join(dir, ".mhl", "skills", skill, "SKILL.md")); err != nil {
			t.Errorf("missing skill %s: %v", skill, err)
		}
		if !strings.Contains(out.String(), skill) {
			t.Errorf("init output does not name skill %s:\n%s", skill, out.String())
		}
	}

	agents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("reading AGENTS.md: %v", err)
	}
	if !strings.Contains(string(agents), ".mhl/skills/mhl-language/SKILL.md") {
		t.Errorf("AGENTS.md does not point at the language skill:\n%s", agents)
	}

	ignore, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatalf("reading .gitignore: %v", err)
	}
	if !strings.Contains(string(ignore), ".mhl/state/") {
		t.Errorf(".gitignore does not ignore run state:\n%s", ignore)
	}
}

// TestInitSkillsLoadThroughTheSkillDeclaration proves the copied SKILL.md
// files are valid input for mhl's own `skill Name from "..."`, the way
// skills/check.sh loads the originals.
func TestInitSkillsLoadThroughTheSkillDeclaration(t *testing.T) {
	dir := t.TempDir()
	if err := cli.Run([]string{"init", dir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("init: %v", err)
	}

	src := `skill MhlLanguage from ".mhl/skills/mhl-language/SKILL.md"
skill MhlWorkflows from ".mhl/skills/mhl-workflows/SKILL.md"
`
	if err := os.WriteFile(filepath.Join(dir, "skills.mh"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var lintBuf bytes.Buffer
	if err := cli.Run([]string{"lint", dir}, &lintBuf); err != nil {
		t.Fatalf("lint: %v\n%s", err, lintBuf.String())
	}
}

// TestInitRefusesAnExistingProject proves an existing mhlproj.json aborts
// `mhl init` before it writes anything — not even main.mh.
func TestInitRefusesAnExistingProject(t *testing.T) {
	dir := t.TempDir()
	original := []byte(`{"mhl": "1.0.0"}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, "mhlproj.json"), original, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := cli.Run([]string{"init", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error for an existing mhlproj.json, got nil")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("init wrote files next to an existing mhlproj.json: %v", names)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "mhlproj.json"))
	if !bytes.Equal(got, original) {
		t.Errorf("mhlproj.json was overwritten; got:\n%s", got)
	}
}

// TestInitSkipsExistingAuxiliaryFiles proves `mhl init` works inside an
// existing repository: a .gitignore (or AGENTS.md) already there is left
// untouched and reported, and the project is still scaffolded.
func TestInitSkipsExistingAuxiliaryFiles(t *testing.T) {
	dir := t.TempDir()
	ignorePath := filepath.Join(dir, ".gitignore")
	original := []byte("node_modules/\n")
	if err := os.WriteFile(ignorePath, original, 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := cli.Run([]string{"init", dir}, &out); err != nil {
		t.Fatalf("init: %v", err)
	}

	got, err := os.ReadFile(ignorePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Errorf(".gitignore was overwritten; got:\n%s", got)
	}
	if !strings.Contains(out.String(), "skipped "+ignorePath) {
		t.Errorf("init output does not report the skipped .gitignore:\n%s", out.String())
	}
	for _, p := range []string{"main.mh", "mhlproj.json", "AGENTS.md", filepath.Join(".mhl", "skills", "mhl-language", "SKILL.md")} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("expected %s to be created: %v", p, err)
		}
	}
}

// TestInitRefusesToOverwriteAnExistingFile proves the fail-closed stance:
// a second `mhl init` in the same directory doesn't clobber the first
// main.mh, or any other pre-existing one.
func TestInitRefusesToOverwriteAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.mh")
	original := []byte("// hand-written, do not touch\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatalf("seeding main.mh: %v", err)
	}

	err := cli.Run([]string{"init", dir}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected an error for an existing main.mh, got nil")
	}

	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("reading main.mh: %v", readErr)
	}
	if string(got) != string(original) {
		t.Errorf("main.mh was overwritten; got:\n%s", got)
	}
}

// TestInitDefaultsToTheCurrentDirectory proves `mhl init` with no argument
// scaffolds in ".", not some other implicit location.
func TestInitDefaultsToTheCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	defer func() { _ = os.Chdir(wd) }()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	if err := cli.Run([]string{"init"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := os.Stat("main.mh"); err != nil {
		t.Fatalf("expected ./main.mh to exist: %v", err)
	}
}
