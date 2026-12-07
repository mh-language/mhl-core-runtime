package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
)

// reservedArchive is a release-shaped archive of package id at version, with
// a binary for this host; its bytes, and so its sha256, depend only on id and
// version.
func reservedArchive(t *testing.T, id, version string) ([]byte, string) {
	t.Helper()
	exe := "pkg/bin/x-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	files := map[string][]byte{
		"pkg/extension.json": []byte(`{"id":"` + id + `","version":"` + version + `","api_version":"1","executable":"bin/x","declarations":[{"kind":"demo"}]}`),
		exe:                  []byte("#!/bin/sh\nexit 0\n"),
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(files[n])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(files[n]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

// reservedPackageDir writes an installable package directory of id.
func reservedPackageDir(t *testing.T, dir, id string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extension.json"), []byte(
		`{"id":"`+id+`","version":"0.0.1-dev","api_version":"1","executable":"bin/x","declarations":[{"kind":"demo"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "x"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// archiveServer serves each path's body and counts the requests.
type archiveServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func serveArchives(t *testing.T, bodies map[string][]byte) *archiveServer {
	t.Helper()
	s := &archiveServer{hits: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		s.mu.Unlock()
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *archiveServer) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.hits {
		n += h
	}
	return n
}

func lockEntry(t *testing.T, lockPath, id string) (external.LockEntry, bool) {
	t.Helper()
	lock, err := external.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := lock.Extensions[id]
	return e, ok
}

// TestExtensionInstallReservesTheOfficialNamespace: a package whose id starts
// with "mhl." installs from a remote only as the archive the official list
// pins (its sha256, from any URL). Another archive, or one the list does not
// know, is refused before anything is written, unless --allow-unofficial;
// a local directory is allowed with a warning. Both exceptions are marked
// unofficial in the lock. Other ids are untouched.
func TestExtensionInstallReservesTheOfficialNamespace(t *testing.T) {
	official, officialSum := reservedArchive(t, "mhl.demo", "1.0.0")
	fork, forkSum := reservedArchive(t, "mhl.demo", "1.0.0-fork")
	other, otherSum := reservedArchive(t, "mhl.other", "1.0.0")
	plain, plainSum := reservedArchive(t, "dev.demo.y", "1.0.0")
	srv := serveArchives(t, map[string][]byte{
		"/official.tar.gz": official, "/mirror.tar.gz": official, "/fork.tar.gz": fork,
		"/other.tar.gz": other, "/plain.tar.gz": plain,
	})
	officialSource := srv.URL + "/official.tar.gz#sha256=" + officialSum
	defer cli.SetOfficialList(map[string]string{"mhl.demo": officialSource})()

	proj := t.TempDir()
	t.Chdir(proj)
	lockPath := filepath.Join(proj, ".mhl", "extensions.lock")
	install := func(args ...string) (string, error) {
		var buf bytes.Buffer
		err := cli.Run(append([]string{"extension", "install"}, args...), &buf)
		return buf.String(), err
	}

	// The official archive, by id or from a mirror with the same sha256.
	for _, spec := range []string{"mhl.demo", srv.URL + "/mirror.tar.gz#sha256=" + officialSum} {
		if got, err := install(spec); err != nil {
			t.Fatalf("install %s: %v\n%s", spec, err, got)
		} else if strings.Contains(got, "warning") {
			t.Errorf("install %s warned: %q", spec, got)
		}
		if e, _ := lockEntry(t, lockPath, "mhl.demo"); e.Unofficial || e.Version != "1.0.0" {
			t.Fatalf("install %s: lock entry %+v, want the official 1.0.0", spec, e)
		}
	}

	// Another archive of the id: refused, the official install left in place.
	forkSource := srv.URL + "/fork.tar.gz#sha256=" + forkSum
	_, err := install(forkSource)
	if err == nil || !strings.Contains(err.Error(), `mhl.demo: ids starting with "mhl." are reserved for the official packages, and this is not the archive the official list pins; install the official one with `+"`mhl extension install mhl.demo`"+`, or pass --allow-unofficial`) {
		t.Fatalf("a fork from a URL: err = %v", err)
	}
	if e, _ := lockEntry(t, lockPath, "mhl.demo"); e.Version != "1.0.0" || e.Unofficial {
		t.Fatalf("a refused install changed the lock: %+v", e)
	}
	// An unpinned archive cannot be the official one either.
	if _, err := install(srv.URL + "/official.tar.gz"); err == nil || !strings.Contains(err.Error(), "reserved for the official packages") {
		t.Fatalf("an unpinned archive: err = %v", err)
	}
	// An mhl.* id the list does not have.
	if _, err := install(srv.URL + "/other.tar.gz#sha256=" + otherSum); err == nil ||
		!strings.Contains(err.Error(), `this runtime's official list has no mhl.other; pass --allow-unofficial to take it anyway`) {
		t.Fatalf("an unlisted mhl.* id: err = %v", err)
	}
	if _, ok := lockEntry(t, lockPath, "mhl.other"); ok {
		t.Fatal("a refused install wrote mhl.other to the lock")
	}

	// --allow-unofficial, after the source as a package's smoke.sh passes it.
	got, err := install(forkSource, "--allow-unofficial")
	if err != nil {
		t.Fatalf("--allow-unofficial: %v\n%s", err, got)
	}
	if !strings.Contains(got, "warning: mhl.demo is not the archive the official list pins (--allow-unofficial): the lock marks it unofficial") {
		t.Errorf("no warning: %q", got)
	}
	if e, _ := lockEntry(t, lockPath, "mhl.demo"); !e.Unofficial || e.Version != "1.0.0-fork" || e.Source != forkSource {
		t.Fatalf("lock entry %+v, want the fork marked unofficial", e)
	}
	if raw, _ := os.ReadFile(lockPath); !strings.Contains(string(raw), `"unofficial": true`) {
		t.Fatalf("the lock file does not record it:\n%s", raw)
	}

	// A local directory: a development build, allowed with a warning.
	dir := reservedPackageDir(t, filepath.Join(t.TempDir(), "mhl-demo"), "mhl.demo")
	got, err = install(dir)
	if err != nil {
		t.Fatalf("a local directory: %v\n%s", err, got)
	}
	if !strings.Contains(got, "warning: mhl.demo is an official package id, here from a local directory (a development build): the lock marks it unofficial") {
		t.Errorf("no warning: %q", got)
	}
	if e, _ := lockEntry(t, lockPath, "mhl.demo"); !e.Unofficial || e.Version != "0.0.1-dev" {
		t.Fatalf("lock entry %+v, want the directory build marked unofficial", e)
	}

	// Reinstalled by id, the official archive drops the mark.
	if got, err := install("mhl.demo"); err != nil {
		t.Fatalf("reinstall by id: %v\n%s", err, got)
	}
	if e, _ := lockEntry(t, lockPath, "mhl.demo"); e.Unofficial {
		t.Fatalf("the official archive is still marked unofficial: %+v", e)
	}

	// An id outside the namespace is not concerned.
	if got, err := install(srv.URL + "/plain.tar.gz#sha256=" + plainSum); err != nil || strings.Contains(got, "warning") {
		t.Fatalf("dev.demo.y: err = %v, output %q", err, got)
	}
	if e, _ := lockEntry(t, lockPath, "dev.demo.y"); e.Unofficial {
		t.Fatalf("dev.demo.y marked unofficial: %+v", e)
	}

	// The arguments: one source, known flags only.
	if _, err := install("--allow-unofficial"); err == nil || !strings.Contains(err.Error(), "usage: mhl extension install") {
		t.Fatalf("no source: err = %v", err)
	}
	if _, err := install(dir, "--force"); err == nil || !strings.Contains(err.Error(), `unknown flag "--force"`) {
		t.Fatalf("an unknown flag: err = %v", err)
	}
	if _, err := install(dir, dir); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("two sources: err = %v", err)
	}
}

// TestExtensionBundleReservesTheOfficialNamespace: `mhl extension bundle`
// applies install's rule. A remote `mhl.*` archive the official list does not
// pin is refused before it is downloaded, a current bundle included, unless
// --allow-unofficial; a local directory is allowed with a warning; the bundle
// lock marks both, and a bundle marked otherwise than the rule says is
// rebuilt.
func TestExtensionBundleReservesTheOfficialNamespace(t *testing.T) {
	official, officialSum := reservedArchive(t, "mhl.demo", "1.0.0")
	fork, forkSum := reservedArchive(t, "mhl.demo", "1.0.0-fork")
	srv := serveArchives(t, map[string][]byte{"/official.tar.gz": official, "/fork.tar.gz": fork})
	officialSource := srv.URL + "/official.tar.gz#sha256=" + officialSum
	forkSource := srv.URL + "/fork.tar.gz#sha256=" + forkSum
	restore := cli.SetOfficialList(map[string]string{"mhl.demo": officialSource})
	defer func() { restore() }()

	work := t.TempDir()
	out := filepath.Join(work, "extensions")
	bundleLock := filepath.Join(out, external.BundleLockName)
	bundle := func(pin map[string]string, extra ...string) (string, error) {
		var buf bytes.Buffer
		args := append([]string{"extension", "bundle", writePin(t, work, pin), "--out", out}, extra...)
		err := cli.Run(args, &buf)
		return buf.String(), err
	}

	if _, err := bundle(map[string]string{"mhl.demo": forkSource}); err == nil ||
		!strings.Contains(err.Error(), "bundling mhl.demo: mhl.demo: ids starting with \"mhl.\" are reserved for the official packages") {
		t.Fatalf("a fork: err = %v", err)
	}
	if n := srv.requests(); n != 0 {
		t.Fatalf("a refused archive was downloaded (%d requests)", n)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("a refused bundle wrote %s", out)
	}

	got, err := bundle(map[string]string{"mhl.demo": forkSource}, "--allow-unofficial")
	if err != nil {
		t.Fatalf("--allow-unofficial: %v\n%s", err, got)
	}
	if !strings.Contains(got, "warning: mhl.demo is not the archive the official list pins") {
		t.Errorf("no warning: %q", got)
	}
	if e, _ := lockEntry(t, bundleLock, "mhl.demo"); !e.Unofficial {
		t.Fatalf("bundle lock entry %+v, want it marked unofficial", e)
	}
	// Current as it is, the bundle still needs the flag.
	if _, err := bundle(map[string]string{"mhl.demo": forkSource}); err == nil || !strings.Contains(err.Error(), "reserved for the official packages") {
		t.Fatalf("a current bundle skipped the rule: err = %v", err)
	}

	// The official archive: no mark, no warning.
	if got, err := bundle(map[string]string{"mhl.demo": officialSource}); err != nil || strings.Contains(got, "warning") {
		t.Fatalf("the official archive: err = %v, output %q", err, got)
	}
	if e, _ := lockEntry(t, bundleLock, "mhl.demo"); e.Unofficial {
		t.Fatalf("the official archive marked unofficial: %+v", e)
	}

	// Once the list pins another archive, the same bundle is marked wrong and
	// rebuilt rather than kept as current.
	restore()
	restore = cli.SetOfficialList(map[string]string{"mhl.demo": forkSource})
	got, err = bundle(map[string]string{"mhl.demo": officialSource}, "--allow-unofficial")
	if err != nil {
		t.Fatalf("relisted: %v\n%s", err, got)
	}
	if strings.Contains(got, "is up to date") {
		t.Fatalf("a bundle marked otherwise than the rule was kept: %q", got)
	}
	if e, _ := lockEntry(t, bundleLock, "mhl.demo"); !e.Unofficial {
		t.Fatalf("relisted: bundle lock entry %+v, want it marked unofficial", e)
	}

	// A local directory: allowed with a warning, marked.
	dir := reservedPackageDir(t, filepath.Join(work, "mhl-demo"), "mhl.demo")
	got, err = bundle(map[string]string{"mhl.demo": dir})
	if err != nil {
		t.Fatalf("a local directory: %v\n%s", err, got)
	}
	if !strings.Contains(got, "warning: mhl.demo is an official package id, here from a local directory") {
		t.Errorf("no warning: %q", got)
	}
	if e, _ := lockEntry(t, bundleLock, "mhl.demo"); !e.Unofficial {
		t.Fatalf("a directory build: bundle lock entry %+v, want it marked unofficial", e)
	}
}
