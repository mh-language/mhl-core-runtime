package external

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// selfContained writes a project whose package carries its own executable and
// pins both hashes, computed through the project's path to the package.
func selfContained(t *testing.T, root, id string) (exe string) {
	t.Helper()
	dir := filepath.Join(root, ".mhl", "extensions", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(Manifest{
		ID: id, Version: "1.0.0", APIVersion: APIVersion, Executable: "run.exe",
		Declares: []extension.DeclarationSpec{{Kind: "fake"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(dir, "run.exe")
	for path, data := range map[string][]byte{filepath.Join(dir, "extension.json"): b, exe: []byte("the binary")} {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pin(t, root, id)
	return exe
}

// pin locks the package with id as it is on disk now.
func pin(t *testing.T, root, id string) {
	t.Helper()
	dir := filepath.Join(root, ".mhl", "extensions", id)
	pkg, err := HashPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := HashFile(filepath.Join(dir, "run.exe"))
	if err != nil {
		t.Fatal(err)
	}
	editLock(t, root, func(l *Lock) {
		l.Extensions[id] = LockEntry{Version: "1.0.0", SHA256: exe, PackageSHA256: pkg}
	})
}

func editLock(t *testing.T, root string, edit func(*Lock)) {
	t.Helper()
	path := filepath.Join(root, LockPath)
	lock, err := LoadLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Extensions == nil {
		lock.Extensions = map[string]LockEntry{}
	}
	edit(lock)
	if err := lock.Save(path); err != nil {
		t.Fatal(err)
	}
}

func discover(t *testing.T, root string) *Set {
	t.Helper()
	t.Setenv(BundledDirEnv, "")
	set, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Problems()) != 0 {
		t.Fatalf("unexpected problems: %+v", set.Problems())
	}
	return set
}

// TestLoadChecksOnlyWhatIsUsed: a changed package nothing declares costs no
// hash and raises no problem, and still cannot start a process.
func TestLoadChecksOnlyWhatIsUsed(t *testing.T) {
	root := t.TempDir()
	selfContained(t, root, "com.test.used")
	changed := selfContained(t, root, "com.test.unused")
	if err := os.WriteFile(changed, []byte("another binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	set := discover(t, root)
	if p := set.Load(extension.Use{Kind: "fake", Provider: "com.test.used"}, extension.Use{Kind: "other"}); len(p) != 0 {
		t.Fatalf("problems = %+v, want none: nothing uses the changed package", p)
	}
	if len(set.Extensions()) != 2 {
		t.Fatalf("extensions = %d, want both", len(set.Extensions()))
	}
	for _, e := range set.exts {
		if e.ID() != "com.test.unused" {
			continue
		}
		if _, err := e.process(context.Background()); err == nil || !strings.Contains(err.Error(), "package sha256 does not match") {
			t.Fatalf("an unchecked changed package started: %v", err)
		}
	}

	// A declaration with no `from` may resolve to any provider of the kind.
	p := discover(t, root).Load(extension.Use{Kind: "fake"})
	if len(p) != 1 || p[0].ID != "com.test.unused" {
		t.Fatalf("problems = %+v, want the changed package", p)
	}
}

// TestLoadHashesACoveredExecutableOnce: the package hash vouches for an
// executable inside the package. doctor still compares both hashes.
func TestLoadHashesACoveredExecutableOnce(t *testing.T) {
	root := t.TempDir()
	exe := selfContained(t, root, "com.test.fake")
	editLock(t, root, func(l *Lock) {
		e := l.Extensions["com.test.fake"]
		e.SHA256 = strings.Repeat("0", 64)
		l.Extensions["com.test.fake"] = e
	})
	if p := discover(t, root).Load(extension.Use{Kind: "fake"}); len(p) != 0 {
		t.Fatalf("the executable was hashed apart from its package: %+v", p)
	}
	sts, err := Inspect(root)
	if err != nil || len(sts) != 1 || !strings.Contains(sts[0].Problem, "executable sha256 does not match") {
		t.Fatalf("Inspect = %+v, %v, want the executable hash reported", sts, err)
	}

	if err := os.WriteFile(exe, []byte("another binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := discover(t, root).Load(extension.Use{Kind: "fake"}); len(p) != 1 || !strings.Contains(p[0].Message, "package sha256 does not match") {
		t.Fatalf("a changed executable was not refused: %+v", p)
	}
}

// TestLoadHashesAnExecutableThePackageHashMisses: a package directory that is
// itself a link is not walked, so its hash covers no file; the executable's
// own hash is then what refuses a changed binary.
func TestLoadHashesAnExecutableThePackageHashMisses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	root, real := t.TempDir(), filepath.Join(t.TempDir(), "pkg")
	dir := filepath.Dir(selfContained(t, root, "com.test.fake"))
	if err := os.Rename(dir, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, dir); err != nil {
		t.Fatal(err)
	}
	pin(t, root, "com.test.fake")
	if p := discover(t, root).Load(extension.Use{Kind: "fake"}); len(p) != 0 {
		t.Fatalf("problems = %+v", p)
	}
	if err := os.WriteFile(filepath.Join(real, "run.exe"), []byte("another binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := discover(t, root).Load(extension.Use{Kind: "fake"}); len(p) != 1 || !strings.Contains(p[0].Message, "executable sha256 does not match") {
		t.Fatalf("a changed executable was not refused: %+v", p)
	}
}
