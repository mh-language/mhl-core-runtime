package external

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// writeBundle lays out a bundled-extensions directory — <dir>/<id>/extension.json
// (the test binary as the fake extension) plus <dir>/extensions.lock — and
// points BundledDirEnv at it. lockSHA "" pins the real hash.
func writeBundle(t *testing.T, lockSHA string, ids ...string) string {
	t.Helper()
	dir := t.TempDir()
	sha := lockSHA
	if sha == "" {
		var err error
		if sha, err = fileSHA256(testBinary); err != nil {
			t.Fatal(err)
		}
	}
	lock := Lock{Extensions: map[string]LockEntry{}}
	for _, id := range ids {
		extDir := filepath.Join(dir, id)
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			t.Fatal(err)
		}
		man := Manifest{
			ID: id, Version: "2.0.0", APIVersion: APIVersion,
			Executable: testBinary,
			Args:       []string{"-test.run=^$"},
			Env:        []string{"GO_WANT_HELPER_PROCESS=1"},
			Declares:   []extension.DeclarationSpec{{Kind: "fake", Documentation: "bundled " + id}},
		}
		b, _ := json.MarshalIndent(man, "", "  ")
		if err := os.WriteFile(filepath.Join(extDir, "extension.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		lock.Extensions[id] = LockEntry{Version: "2.0.0", SHA256: sha}
	}
	if err := lock.Save(filepath.Join(dir, BundleLockName)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BundledDirEnv, dir)
	return dir
}

func originsByID(set *Set) map[string]extension.Origin {
	out := map[string]extension.Origin{}
	for _, e := range set.exts {
		out[e.ID()] = e.Origin()
	}
	return out
}

func TestDiscoverLoadsBundledExtensions(t *testing.T) {
	writeBundle(t, "", "com.test.bundled")
	project := t.TempDir() // no lock at all

	set, err := Discover(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Problems()) != 0 {
		t.Fatalf("unexpected problems: %+v", set.Problems())
	}
	if got := originsByID(set); len(got) != 1 || got["com.test.bundled"] != extension.OriginBundled {
		t.Fatalf("origins = %v, want com.test.bundled as bundled", got)
	}
	t.Cleanup(set.CloseAll)

	// It runs like any other: a declaration of its kind, no `from`, binds it.
	reg := extension.NewRegistry(&recordingHost{})
	for _, e := range set.Extensions() {
		if err := reg.TryRegister(e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := reg.Call(context.Background(), extension.CallRequest{
		Declaration: extension.Declaration{Kind: "fake", Name: "F"},
		Method:      "echo",
		Args:        []extension.Value{"from the bundle"},
	})
	if err != nil || got != "from the bundle" {
		t.Fatalf("echo = %#v, %v", got, err)
	}
}

// TestDiscoverProjectLockWinsOverBundledID: the project's pin of an id is the
// one loaded; the bundled copy is skipped without a problem.
func TestDiscoverProjectLockWinsOverBundledID(t *testing.T) {
	writeBundle(t, "", "com.test.fake", "com.test.other")
	project := scaffold(t, "com.test.fake", "", true)

	set, err := Discover(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Problems()) != 0 {
		t.Fatalf("unexpected problems: %+v", set.Problems())
	}
	got := originsByID(set)
	if len(got) != 2 || got["com.test.fake"] != extension.OriginProject || got["com.test.other"] != extension.OriginBundled {
		t.Fatalf("origins = %v, want com.test.fake from the project, com.test.other bundled", got)
	}

	// Even a broken project entry keeps the bundled copy out: it is
	// reported, never silently replaced.
	broken := scaffold(t, "com.test.fake", strings.Repeat("0", 64), true)
	set, err = Discover(broken)
	if err != nil {
		t.Fatal(err)
	}
	problems := set.Load(extension.Use{Kind: "fake"})
	if got := originsByID(set); len(got) != 1 || got["com.test.other"] != extension.OriginBundled {
		t.Fatalf("origins = %v, want only com.test.other", got)
	}
	if len(problems) != 1 || problems[0].ID != "com.test.fake" {
		t.Fatalf("problems = %+v, want the broken project entry", problems)
	}
}

func TestDiscoverBundledHashMismatchIsAProblem(t *testing.T) {
	writeBundle(t, strings.Repeat("0", 64), "com.test.bundled")
	set, err := Discover(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := set.Load(extension.Use{Kind: "fake"})
	if len(set.exts) != 0 {
		t.Fatalf("a bundled extension with a bad hash was loaded")
	}
	if len(p) != 1 || !strings.HasPrefix(p[0].Message, "bundled: executable sha256 does not match") {
		t.Fatalf("problems = %+v", p)
	}
}

func TestBundledDirEnvEmptyTurnsBundlesOff(t *testing.T) {
	writeBundle(t, "", "com.test.bundled")
	t.Setenv(BundledDirEnv, "")
	if dir, ok := BundledDir(); ok {
		t.Fatalf("BundledDir = %q, want none", dir)
	}
	set, err := Discover(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(set.exts) != 0 {
		t.Fatal("bundled extension loaded with bundles turned off")
	}
}

// TestBundledCandidatesNextToTheExecutable: the archive layout (extensions/
// beside the binary) is tried before the FHS one (lib/mhl/extensions beside
// bin/), and a candidate counts only when it holds the bundle lock.
func TestBundledCandidatesNextToTheExecutable(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "bin", "mhl")
	got := bundledCandidates(exe)
	want := []string{filepath.Join(root, "bin", "extensions"), filepath.Join(root, "bin", "..", "lib", "mhl", "extensions")}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("candidates = %q, want %q", got, want)
	}
	fhs := filepath.Join(root, "lib", "mhl", "extensions")
	if err := os.MkdirAll(fhs, 0o755); err != nil {
		t.Fatal(err)
	}
	if hasBundleLock(fhs) {
		t.Fatal("an empty directory is not a bundle")
	}
	if err := os.WriteFile(filepath.Join(fhs, BundleLockName), []byte(`{"extensions":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !hasBundleLock(got[1]) {
		t.Fatal("the FHS candidate should hold the bundle lock")
	}
}

func TestInspectListsBundledWithOrigin(t *testing.T) {
	writeBundle(t, "", "com.test.fake", "com.test.other")
	project := scaffold(t, "com.test.fake", "", true)

	statuses, err := Inspect(project)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id       string
		origin   extension.Origin
		shadowed bool
	}
	var got []row
	for _, s := range statuses {
		if !s.OK {
			t.Fatalf("%s not OK: %s", s.ID, s.Problem)
		}
		got = append(got, row{s.ID, s.Origin, s.Shadowed})
	}
	want := []row{
		{"com.test.fake", extension.OriginProject, false},
		{"com.test.fake", extension.OriginBundled, true},
		{"com.test.other", extension.OriginBundled, false},
	}
	if len(got) != len(want) {
		t.Fatalf("statuses = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statuses = %+v, want %+v", got, want)
		}
	}
}

// specBuiltin is a built-in serving "fake", registered once for this package.
type specBuiltin struct{}

func (specBuiltin) ID() string      { return "test.builtin" }
func (specBuiltin) Version() string { return "0.0.1" }
func (specBuiltin) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{Kind: "fake", Documentation: "builtin"}}
}
func (specBuiltin) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (specBuiltin) Bind(extension.Declaration, extension.HostContext) (extension.Instance, error) {
	return nil, nil
}

var registerSpecBuiltin sync.Once

// TestSpecForFollowsTheRuntimePrecedence: from a file, the spec of a kind is
// the project's locked extension's, else the bundled one's, else the
// built-in's — and `from "<id>"` reaches a shadowed one.
func TestSpecForFollowsTheRuntimePrecedence(t *testing.T) {
	registerSpecBuiltin.Do(func() { extension.RegisterBuiltin(specBuiltin{}) })
	t.Setenv(BundledDirEnv, "")

	which := func(spec extension.DeclarationSpec, ok bool) string {
		switch {
		case !ok:
			return "none"
		case spec.Documentation != "":
			return spec.Documentation
		default:
			return "project" // scaffold's manifest has no documentation
		}
	}
	outside := filepath.Join(t.TempDir(), "main.mh")
	if got := which(SpecFor(outside, "fake", "")); got != "builtin" {
		t.Fatalf("no project, no bundle: %s, want builtin", got)
	}

	writeBundle(t, "", "com.test.bundled")
	if got := which(SpecFor(outside, "fake", "")); got != "bundled com.test.bundled" {
		t.Fatalf("with a bundle: %s, want the bundled one", got)
	}

	project := scaffold(t, "com.test.fake", "", true)
	file := filepath.Join(project, "flows", "main.mh") // below the root: found by walking up
	if got := which(SpecFor(file, "fake", "")); got != "project" {
		t.Fatalf("in the project: %s, want the project's", got)
	}
	if got := which(SpecFor(file, "fake", "test.builtin")); got != "builtin" {
		t.Fatalf(`from "test.builtin": %s, want the shadowed built-in`, got)
	}
	if got := which(SpecFor(file, "fake", "no.such.id")); got != "none" {
		t.Fatalf("unknown provider: %s, want none", got)
	}

	var ids []string
	for _, p := range Providers(file, "fake") {
		ids = append(ids, p.ID+"/"+p.Origin.String())
	}
	if want := "com.test.bundled/bundled com.test.fake/project test.builtin/builtin"; strings.Join(ids, " ") != want {
		t.Fatalf("Providers = %v, want %s", ids, want)
	}
}

// TestDiscoverBundledPackageHashIgnoresPermissions: a bundle is built on one
// machine and runs on another — Windows reports every file as 0666, a VSIX or
// an extraction under another umask can change bits — so the package hash of
// a bundle lock covers paths and bytes, never permissions. Bytes still count.
func TestDiscoverBundledPackageHashIgnoresPermissions(t *testing.T) {
	dir := writeBundle(t, "", "com.test.bundled")
	pkg := filepath.Join(dir, "com.test.bundled")
	sum, err := HashPackageContent(pkg)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, BundleLockName)
	lock, err := LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	entry := lock.Extensions["com.test.bundled"]
	entry.PackageSHA256 = sum
	lock.Extensions["com.test.bundled"] = entry
	if err := lock.Save(lockPath); err != nil {
		t.Fatal(err)
	}

	manifest := filepath.Join(pkg, "extension.json")
	if err := os.Chmod(manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := Discover(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if p := set.Load(extension.Use{Kind: "fake"}); len(set.exts) != 1 || len(p) != 0 {
		t.Fatalf("a bundle whose permissions changed was not loaded: problems = %+v", p)
	}

	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err = Discover(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if p := set.Load(extension.Use{Kind: "fake"}); len(set.exts) != 0 || len(p) != 1 || !strings.Contains(p[0].Message, "package sha256 does not match") {
		t.Fatalf("a bundle whose bytes changed: exts = %d, problems = %+v", len(set.exts), p)
	}
}

func TestHashPackageContentIgnoresOnlyPermissions(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(d, "x"), []byte("same"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(b, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	ha, _ := HashPackageContent(a)
	hb, _ := HashPackageContent(b)
	if ha != hb {
		t.Fatalf("permissions changed the content hash: %s vs %s", ha, hb)
	}
	if pa, _ := HashPackage(a); pa == ha {
		t.Fatalf("HashPackage and HashPackageContent should differ (HashPackage covers permissions)")
	}
	if err := os.WriteFile(filepath.Join(b, "x"), []byte("diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	if hb, _ = HashPackageContent(b); ha == hb {
		t.Fatalf("different bytes, same content hash")
	}
}

// TestExecutableMode: Windows reports no execute bits (Go's FileMode there is
// 0666 or 0444), so only elsewhere does a missing one mean "won't run".
func TestExecutableMode(t *testing.T) {
	for _, tt := range []struct {
		goos string
		mode os.FileMode
		want bool
	}{
		{"linux", 0o755, true},
		{"darwin", 0o700, true},
		{"linux", 0o644, false},
		{"windows", 0o666, true},
		{"windows", 0o444, true},
	} {
		if got := executableMode(tt.goos, tt.mode); got != tt.want {
			t.Errorf("executableMode(%s, %v) = %v, want %v", tt.goos, tt.mode, got, tt.want)
		}
	}
}
