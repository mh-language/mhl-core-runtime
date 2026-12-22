package usercache

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func requireOwners(t *testing.T) {
	t.Helper()
	if !ownersKnown {
		t.Skip("no record is trusted on " + runtime.GOOS)
	}
}

func TestDir(t *testing.T) {
	requireOwners(t)
	const env = "MHL_USERCACHE_TEST_DIR"
	for _, off := range []string{"off", ""} {
		t.Setenv(env, off)
		if dir, ok := Dir(env, "sub"); ok {
			t.Errorf("%q: dir %q, want none", off, dir)
		}
	}
	t.Setenv(env, "rel")
	wd, _ := os.Getwd()
	if dir, ok := Dir(env, "sub"); !ok || dir != filepath.Join(wd, "rel") {
		t.Errorf("relative: %q %v, want it made absolute (and no sub)", dir, ok)
	}
	t.Setenv(env, "")
	os.Unsetenv(env)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Skip("no user cache dir here")
	}
	if dir, ok := Dir(env, "sub"); !ok || dir != filepath.Join(base, "mhl", "sub") {
		t.Errorf("unset: %q %v, want %q", dir, ok, filepath.Join(base, "mhl", "sub"))
	}
}

func writeBytes(b string) func(io.Writer) error {
	return func(w io.Writer) error { _, err := io.WriteString(w, b); return err }
}

func TestWriteAndTrusted(t *testing.T) {
	requireOwners(t)
	dir := filepath.Join(t.TempDir(), "records")
	path := filepath.Join(dir, "a.json")
	if err := Write(dir, path, writeBytes("one")); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, path, writeBytes("two")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "two" {
		t.Fatalf("record %q, want the second write", b)
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v, want 0700", info.Mode().Perm())
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 || !Trusted(info) {
		t.Fatalf("record %v %v: want 0600 and trusted", info, err)
	}
	for _, mode := range []fs.FileMode{0o620, 0o602} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if info, _ := os.Lstat(path); Trusted(info) {
			t.Errorf("a record of mode %v is trusted", mode)
		}
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(link); Trusted(info) {
		t.Error("a link is trusted")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "a.json" && e.Name() != "link.json" {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}

func TestWriteEncodesNothingWhereItCannotWrite(t *testing.T) {
	requireOwners(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	called := false
	err := Write(dir, filepath.Join(dir, "a.json"), func(io.Writer) error { called = true; return nil })
	if err == nil || called {
		t.Fatalf("err %v, write called %v: want an error before any encoding", err, called)
	}
	// A failed encoding leaves nothing behind.
	ok := t.TempDir()
	if err := Write(ok, filepath.Join(ok, "a.json"), func(io.Writer) error { return errors.New("no") }); err == nil {
		t.Fatal("a failed encoding was written")
	}
	if entries, _ := os.ReadDir(ok); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	keep := touch("keep.json", 0)
	touch("gone.json", 0)
	touch("stays.json", 0)
	touch("note.txt", 0)
	touch(tempPrefix+"old", 2*time.Hour)
	touch(tempPrefix+"new", time.Minute)
	var asked []string
	Prune(dir, keep, 0, func(path string, _ fs.DirEntry) bool {
		asked = append(asked, filepath.Base(path))
		return filepath.Base(path) == "gone.json"
	})
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"gone.json", "stays.json"}) {
		t.Errorf("asked about %v, want the records but keep", asked)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := []string{tempPrefix + "new", "keep.json", "note.txt", "stays.json"}; !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
	// scan caps how many entries one prune looks at.
	n := 0
	Prune(dir, "", 1, func(string, fs.DirEntry) bool { n++; return false })
	if n != 0 {
		t.Errorf("a scan of 1 asked about %d records (the first entry is not one)", n)
	}
}
