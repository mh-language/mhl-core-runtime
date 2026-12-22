package external

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withManifestCache is withVerifyCache for the manifest records: it returns
// their directory and counts the loads that read the files.
func withManifestCache(t *testing.T, settle time.Duration) (dir string, loads *int) {
	t.Helper()
	checks, _ := withVerifyCache(t, settle)
	loads = new(int)
	prev := loadManifestFile
	loadManifestFile = func(path string) (*Manifest, error) {
		*loads++
		return LoadManifest(path)
	}
	t.Cleanup(func() { loadManifestFile = prev })
	return filepath.Join(checks, manifestCacheSub), loads
}

// writeFakeExtensible writes a minimal extension.mh to dir and returns its path.
func writeFakeExtensible(t *testing.T, dir, doc string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "extension.mh")
	src := `/** ` + doc + ` **/
extensible fake {
    manifest: {
        id: "com.test.fake",
        version: "1.0.0",
        api_version: "` + APIVersion + `",
        executable: "run.exe",
        permissions: { secrets: [] }
    }

    properties: {
        name: string /// What to greet.
    }

    hello( /// Says hello.
        who: string /// Whom.
    ): string
}
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// sameManifest compares two manifests as the record keeps them: in their
// JSON form (where an empty list and none are the same: every list is
// omitempty, and every reader goes by its length), and by where they were
// read from.
func sameManifest(a, b *Manifest) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb) && a.dir == b.dir && a.manifestPath == b.manifestPath
}

// TestManifestCacheReturnsWhatLoadManifestDoes: every official package's
// manifest comes back from its record as LoadManifest reads it.
func TestManifestCacheReturnsWhatLoadManifestDoes(t *testing.T) {
	_, loads := withManifestCache(t, -time.Second)
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "..", "mhl-packages", "*", "extension.mh"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Skip("no official packages next to the runtime")
	}
	for _, path := range paths {
		want, err := LoadManifest(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for run := 1; run <= 2; run++ {
			got, err := loadManifestCached(path)
			if err != nil {
				t.Fatalf("%s, run %d: %v", path, run, err)
			}
			if !sameManifest(got, want) {
				t.Fatalf("%s, run %d: got %+v\nwant %+v", path, run, got, want)
			}
		}
	}
	if *loads != len(paths) {
		t.Fatalf("read the files %d times for %d manifests, want once each", *loads, len(paths))
	}
}

// TestManifestCacheNoticesAChange: a manifest edited in place, its size and
// modification time put back, is read again; so is one whose
// declarations_file changed.
func TestManifestCacheNoticesAChange(t *testing.T) {
	_, loads := withManifestCache(t, -time.Second)
	dir := t.TempDir()
	path := writeFakeExtensible(t, dir, "One.")
	if m, err := loadManifestCached(path); err != nil || m.Declares[0].Documentation != "One." {
		t.Fatalf("first load: %+v, %v", m, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // past a coarse clock's tick
	writeFakeExtensible(t, dir, "Two.")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if m, err := loadManifestCached(path); err != nil || m.Declares[0].Documentation != "Two." || *loads != 2 {
		t.Fatalf("after the edit: %+v, %v, loads = %d: the old record was used", m, err, *loads)
	}

	jsonDir := t.TempDir()
	manifest := filepath.Join(jsonDir, "extension.json")
	decls := filepath.Join(jsonDir, "declarations.json")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(manifest, `{"id": "com.test.json", "version": "1.0.0", "api_version": "`+APIVersion+`", "executable": "run.exe", "declarations_file": "declarations.json"}`)
	write(decls, `[{"kind": "one"}]`)
	if m, err := loadManifestCached(manifest); err != nil || m.Declares[0].Kind != "one" {
		t.Fatalf("first load: %+v, %v", m, err)
	}
	if _, err := loadManifestCached(manifest); err != nil || *loads != 3 {
		t.Fatalf("second load: %v, loads = %d, want the record used", err, *loads)
	}
	time.Sleep(50 * time.Millisecond)
	write(decls, `[{"kind": "two"}]`)
	if m, err := loadManifestCached(manifest); err != nil || m.Declares[0].Kind != "two" || *loads != 4 {
		t.Fatalf("after the declarations changed: %+v, %v, loads = %d", m, err, *loads)
	}
}

// TestManifestCacheKeepsNoFailure: a manifest that does not load is read,
// and fails the same way, every time.
func TestManifestCacheKeepsNoFailure(t *testing.T) {
	dir, loads := withManifestCache(t, -time.Second)
	path := filepath.Join(t.TempDir(), "extension.mh")
	if err := os.WriteFile(path, []byte("extensible {"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, want := LoadManifest(path)
	for run := 1; run <= 2; run++ {
		if _, err := loadManifestCached(path); err == nil || err.Error() != want.Error() {
			t.Fatalf("run %d: error %v, want %v", run, err, want)
		}
	}
	if *loads != 2 || len(records(t, dir)) != 0 {
		t.Fatalf("loads = %d, records = %v: want every run to read and nothing recorded", *loads, records(t, dir))
	}
}

// TestManifestCacheRecordsOnlySettledFiles: a manifest changed moments ago
// is loaded for that run only.
func TestManifestCacheRecordsOnlySettledFiles(t *testing.T) {
	dir, loads := withManifestCache(t, time.Hour)
	path := writeFakeExtensible(t, t.TempDir(), "Fresh.")
	for range 2 {
		if _, err := loadManifestCached(path); err != nil {
			t.Fatal(err)
		}
	}
	if *loads != 2 || len(records(t, dir)) != 0 {
		t.Fatalf("loads = %d, records = %v: want every run to read and nothing recorded", *loads, records(t, dir))
	}
}

// TestManifestCacheTrustsOnlyItsOwnRecords: a record others could have
// written is not read, and "off" neither reads nor writes one.
func TestManifestCacheTrustsOnlyItsOwnRecords(t *testing.T) {
	dir, loads := withManifestCache(t, -time.Second)
	path := writeFakeExtensible(t, t.TempDir(), "Mine.")
	if _, err := loadManifestCached(path); err != nil {
		t.Fatal(err)
	}
	recs := records(t, dir)
	if len(recs) != 1 {
		t.Fatalf("records = %v, want one", recs)
	}
	if info, err := os.Stat(recs[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %v, %v, want 0600", info.Mode().Perm(), err)
	}
	if err := os.Chmod(recs[0], 0o622); err != nil {
		t.Fatal(err)
	}
	if _, err := loadManifestCached(path); err != nil || *loads != 2 {
		t.Fatalf("loads = %d, %v: a group-writable record was trusted", *loads, err)
	}

	t.Setenv(VerifyCacheEnv, "off")
	if err := os.RemoveAll(filepath.Dir(dir)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := loadManifestCached(path); err != nil {
			t.Fatal(err)
		}
	}
	if *loads != 4 {
		t.Fatalf("loads = %d with the record off, want every run to read", *loads)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a record was written with %s=off: %v", VerifyCacheEnv, err)
	}
}

// TestManifestCacheDropsRecordsOfRemovedManifests: writing a record removes
// those whose manifest is gone.
func TestManifestCacheDropsRecordsOfRemovedManifests(t *testing.T) {
	dir, _ := withManifestCache(t, -time.Second)
	gone := writeFakeExtensible(t, t.TempDir(), "Gone.")
	kept := writeFakeExtensible(t, t.TempDir(), "Kept.")
	if _, err := loadManifestCached(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := loadManifestCached(kept); err != nil {
		t.Fatal(err)
	}
	recs := records(t, dir)
	if len(recs) != 1 {
		t.Fatalf("records = %v, want only the kept manifest's", recs)
	}
	b, err := os.ReadFile(recs[0])
	if err != nil || !strings.Contains(string(b), filepath.Dir(kept)) {
		t.Fatalf("the record left is not the kept manifest's: %s, %v", b, err)
	}
}

// TestDiscoverReadsAnUnchangedManifestOnce: a second discovery (a new run)
// does not read an unchanged manifest, and `mhl extension doctor`/`list`
// (Inspect) always do.
func TestDiscoverReadsAnUnchangedManifestOnce(t *testing.T) {
	_, loads := withManifestCache(t, -time.Second)
	root := t.TempDir()
	selfContained(t, root, "com.test.fake")
	for range 3 {
		discover(t, root)
	}
	if *loads != 1 {
		t.Fatalf("read the manifest %d times over three discoveries, want once", *loads)
	}
	if _, err := Inspect(root); err != nil {
		t.Fatal(err)
	}
	if *loads != 1 {
		t.Fatalf("Inspect read through the record: loads = %d", *loads)
	}
}
