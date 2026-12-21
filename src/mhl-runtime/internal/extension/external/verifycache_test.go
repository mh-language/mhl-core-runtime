package external

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// withVerifyCache points the record at a directory of the test's own, counts
// the runs that hash, and lets the files a test just wrote count as settled
// (settle) unless the test says otherwise.
func withVerifyCache(t *testing.T, settle time.Duration) (dir string, hashes *int) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no change time to stamp files with on " + runtime.GOOS)
	}
	dir = filepath.Join(t.TempDir(), "checks")
	t.Setenv(VerifyCacheEnv, dir)
	hashes = new(int)
	prevSettle, prevHashes := verifyCacheSettle, verifyHashes
	verifyCacheSettle = settle
	verifyHashes = func(m *Manifest, entry LockEntry, origin extension.Origin, both bool) error {
		*hashes++
		return verifyLocked(m, entry, origin, both)
	}
	t.Cleanup(func() { verifyCacheSettle, verifyHashes = prevSettle, prevHashes })
	return dir, hashes
}

// loadFake discovers root and loads its fake extension, as a run would.
func loadFake(t *testing.T, root string) []Problem {
	t.Helper()
	return discover(t, root).Load(extension.Use{Kind: "fake"})
}

func records(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestVerifyCacheSkipsAnUnchangedPackage: the second run (a new Set, as a new
// process would build) does not hash a package the first one verified.
func TestVerifyCacheSkipsAnUnchangedPackage(t *testing.T) {
	dir, hashes := withVerifyCache(t, -time.Second)
	root := t.TempDir()
	selfContained(t, root, "com.test.fake")

	for run := 1; run <= 3; run++ {
		if p := loadFake(t, root); len(p) != 0 {
			t.Fatalf("run %d: problems = %+v", run, p)
		}
	}
	if *hashes != 1 {
		t.Fatalf("hashed %d times, want once", *hashes)
	}
	recs := records(t, dir)
	if len(recs) != 1 {
		t.Fatalf("records = %v, want one", recs)
	}
	if info, err := os.Stat(recs[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %v, %v, want 0600", info.Mode().Perm(), err)
	}
}

// TestVerifyCacheNoticesAChangeThatKeepsSizeAndMTime: putting the old
// modification time back does not hide a change; its change time moved.
func TestVerifyCacheNoticesAChangeThatKeepsSizeAndMTime(t *testing.T) {
	dir, hashes := withVerifyCache(t, -time.Second)
	root := t.TempDir()
	exe := selfContained(t, root, "com.test.fake")
	if p := loadFake(t, root); len(p) != 0 {
		t.Fatalf("problems = %+v", p)
	}
	info, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond) // past a coarse clock's tick
	if err := os.WriteFile(exe, []byte("THE binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(exe, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	p := loadFake(t, root)
	if len(p) != 1 || !strings.Contains(p[0].Message, "package sha256 does not match") {
		t.Fatalf("problems = %+v, want the changed package refused", p)
	}
	if *hashes != 2 {
		t.Fatalf("hashed %d times, want twice", *hashes)
	}
	if recs := records(t, dir); len(recs) != 0 {
		t.Fatalf("the record of a refused package stayed: %v", recs)
	}
}

// TestVerifyCacheRecordsOnlySettledFiles: a package changed moments ago is
// verified for that run only.
func TestVerifyCacheRecordsOnlySettledFiles(t *testing.T) {
	dir, hashes := withVerifyCache(t, time.Hour)
	root := t.TempDir()
	selfContained(t, root, "com.test.fake")
	for range 2 {
		if p := loadFake(t, root); len(p) != 0 {
			t.Fatalf("problems = %+v", p)
		}
	}
	if *hashes != 2 || len(records(t, dir)) != 0 {
		t.Fatalf("hashes = %d, records = %v: want every run to hash and nothing recorded", *hashes, records(t, dir))
	}
}

// TestVerifyCacheTrustsOnlyItsOwnRecords: a record others could have written
// vouches for nothing, and "off" neither reads nor writes one.
func TestVerifyCacheTrustsOnlyItsOwnRecords(t *testing.T) {
	dir, hashes := withVerifyCache(t, -time.Second)
	root := t.TempDir()
	selfContained(t, root, "com.test.fake")
	if p := loadFake(t, root); len(p) != 0 {
		t.Fatalf("problems = %+v", p)
	}
	rec := records(t, dir)[0]
	if err := os.Chmod(rec, 0o622); err != nil {
		t.Fatal(err)
	}
	if p := loadFake(t, root); len(p) != 0 || *hashes != 2 {
		t.Fatalf("problems = %+v, hashes = %d: a group-writable record was trusted", p, *hashes)
	}
	if info, err := os.Stat(rec); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the record was not rewritten as this user's: %v, %v", info.Mode().Perm(), err)
	}

	t.Setenv(VerifyCacheEnv, "off")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if p := loadFake(t, root); len(p) != 0 {
			t.Fatalf("problems = %+v", p)
		}
	}
	if *hashes != 4 {
		t.Fatalf("hashed %d times with the record off, want every run", *hashes)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the record was written with %s=off: %v", VerifyCacheEnv, err)
	}
}

// TestVerifyCacheDropsRecordsOfRemovedPackages: writing a record removes
// those whose package directory is gone.
func TestVerifyCacheDropsRecordsOfRemovedPackages(t *testing.T) {
	dir, _ := withVerifyCache(t, -time.Second)
	gone, kept := t.TempDir(), t.TempDir()
	selfContained(t, gone, "com.test.fake")
	selfContained(t, kept, "com.test.fake")
	if p := loadFake(t, gone); len(p) != 0 {
		t.Fatalf("problems = %+v", p)
	}
	if err := os.RemoveAll(filepath.Join(gone, ".mhl")); err != nil {
		t.Fatal(err)
	}
	if p := loadFake(t, kept); len(p) != 0 {
		t.Fatalf("problems = %+v", p)
	}
	recs := records(t, dir)
	if len(recs) != 1 {
		t.Fatalf("records = %v, want only the kept package's", recs)
	}
	b, err := os.ReadFile(recs[0])
	if err != nil || !strings.Contains(string(b), filepath.Base(kept)) {
		t.Fatalf("the record left is not the kept package's: %s, %v", b, err)
	}
}
