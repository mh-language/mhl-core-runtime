package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

// multiPlatformArchive is a release-shaped package archive: a manifest whose
// "executable" is the stem of one bin/<stem>-<goos>-<goarch> per platform.
func multiPlatformArchive(t *testing.T, id string, platforms ...string) ([]byte, string) {
	t.Helper()
	type file struct {
		body []byte
		mode int64
	}
	files := map[string]file{
		"pkg/extension.json":         {[]byte(`{"id":"` + id + `","version":"1.2.3","api_version":"1","executable":"bin/x","declarations_file":"declarations.json"}`), 0o644},
		"pkg/declarations.json":      {[]byte(`[{"kind":"demo"}]`), 0o644},
		"pkg/README.md":              {[]byte("demo\n"), 0o644},
		"pkg/LICENSE.md":             {[]byte("license\n"), 0o644},
		"pkg/THIRD_PARTY_NOTICES.md": {[]byte("notices\n"), 0o644},
		"pkg/src/main.go":            {[]byte("package main\n"), 0o644}, // never bundled
	}
	for _, p := range platforms {
		name := "pkg/bin/x-" + strings.ReplaceAll(p, "/", "-")
		if strings.HasPrefix(p, "windows/") {
			name += ".exe"
		}
		files[name] = file{[]byte("#!/bin/sh\necho " + p + "\n"), 0o755}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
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

func writePin(t *testing.T, dir string, entries map[string]string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"extensions": entries})
	path := filepath.Join(dir, "bundled-extensions.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestExtensionBundleVendorsOnePlatform: `mhl extension bundle` turns a pin
// of archive URLs into the directory a runtime distribution ships — only the
// target's binary and the package metadata per extension, plus a lock pinning
// both hashes — which `mhl extension list` then reports as bundled.
func TestExtensionBundleVendorsOnePlatform(t *testing.T) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	body, sum := multiPlatformArchive(t, "dev.demo.x", host, "plan9/mips")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()

	work := t.TempDir()
	source := srv.URL + "/x.tar.gz#sha256=" + sum
	pin := writePin(t, work, map[string]string{"dev.demo.x": source})
	out := filepath.Join(work, "dist", "extensions")

	var buf bytes.Buffer
	if err := cli.Run([]string{"extension", "bundle", pin, "--out", out, "--target", "plan9/mips"}, &buf); err != nil {
		t.Fatalf("bundle: %v\n%s", err, buf.String())
	}
	pkg := filepath.Join(out, "dev.demo.x")
	for _, want := range []string{"extension.json", "declarations.json", "README.md", "LICENSE.md", "THIRD_PARTY_NOTICES.md", "bin/x-plan9-mips"} {
		if _, err := os.Stat(filepath.Join(pkg, want)); err != nil {
			t.Errorf("bundle is missing %s: %v", want, err)
		}
	}
	for _, unwanted := range []string{"bin/x-" + strings.ReplaceAll(host, "/", "-"), "src"} {
		if _, err := os.Stat(filepath.Join(pkg, unwanted)); err == nil {
			t.Errorf("bundle should not hold %s", unwanted)
		}
	}
	// Readable by every user: a release archive extracted as root must still
	// serve the bundle to the others (os.MkdirTemp alone gives 0700).
	if fi, err := os.Stat(out); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("bundle dir mode %v, want 0755", fi.Mode().Perm())
	}
	lock, err := os.ReadFile(filepath.Join(out, "extensions.lock"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"lockfile_version": 2`, `"dev.demo.x"`, `"version": "1.2.3"`, `"package_sha256"`, `"source": "` + source + `"`} {
		if !strings.Contains(string(lock), want) {
			t.Errorf("lock missing %s:\n%s", want, lock)
		}
	}

	// Rebuilt for this host, the bundle is what `mhl extension list` sees.
	if err := cli.Run([]string{"extension", "bundle", pin, "--out", out}, &buf); err != nil {
		t.Fatalf("bundle for the host: %v\n%s", err, buf.String())
	}
	t.Setenv("MHL_BUNDLED_EXTENSIONS", out)
	t.Chdir(t.TempDir())
	var list bytes.Buffer
	if err := cli.Run([]string{"extension", "list"}, &list); err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := list.String(); !strings.Contains(got, "dev.demo.x") || !strings.Contains(got, "bundled") || !strings.Contains(got, "[demo] ok") {
		t.Fatalf("list output: %q", got)
	}
	var doctor bytes.Buffer
	if err := cli.Run([]string{"extension", "doctor"}, &doctor); err != nil {
		t.Fatalf("doctor: %v\n%s", err, doctor.String())
	}
	if !strings.Contains(doctor.String(), "ok    dev.demo.x 1.2.3 (bundled with mhl)") {
		t.Fatalf("doctor output: %q", doctor.String())
	}
}

func TestExtensionBundleRefusals(t *testing.T) {
	body, sum := multiPlatformArchive(t, "dev.demo.x", "linux/amd64")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()

	tests := []struct {
		name  string
		pin   map[string]string
		setup func(out string)
		want  string
	}{
		{name: "archive without a digest", pin: map[string]string{"dev.demo.x": srv.URL + "/x.tar.gz"}, want: "must be pinned with #sha256="},
		{name: "wrong digest", pin: map[string]string{"dev.demo.x": srv.URL + "/x.tar.gz#sha256=" + strings.Repeat("0", 64)}, want: "sha256 mismatch"},
		{name: "id differs from the package's", pin: map[string]string{"dev.other": srv.URL + "/x.tar.gz#sha256=" + sum}, want: `the package's id is "dev.demo.x", not the pinned "dev.other"`},
		{name: "no binary for the target", pin: map[string]string{"dev.demo.x": srv.URL + "/x.tar.gz#sha256=" + sum}, want: "no plan9/mips binary"},
		{name: "out is something else", pin: map[string]string{}, setup: func(out string) {
			_ = os.MkdirAll(out, 0o755)
			_ = os.WriteFile(filepath.Join(out, "precious.txt"), []byte("keep"), 0o644)
		}, want: "refusing to replace it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work := t.TempDir()
			out := filepath.Join(work, "extensions")
			if tt.setup != nil {
				tt.setup(out)
			}
			var buf bytes.Buffer
			err := cli.Run([]string{"extension", "bundle", writePin(t, work, tt.pin), "--out", out, "--target", "plan9/mips"}, &buf)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

// TestExtensionBundleEmptyPinRemovesTheBundle: a pin that names nothing means
// the distribution ships no bundle — an existing one is removed.
func TestExtensionBundleEmptyPinRemovesTheBundle(t *testing.T) {
	work := t.TempDir()
	out := filepath.Join(work, "extensions")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "extensions.lock"), []byte(`{"extensions":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cli.Run([]string{"extension", "bundle", writePin(t, work, nil), "--out", out}, &buf); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("the bundle dir should be gone, stat err = %v", err)
	}
}

// TestExtensionBundleSkipsACurrentBundle: rebuilding a distribution (the
// studio's `npm run sidecar` runs on every `tauri dev`) downloads nothing when
// --out already is that pin's bundle for that platform, intact. Another
// platform, a changed pin or a modified file rebuilds it.
func TestExtensionBundleSkipsACurrentBundle(t *testing.T) {
	body, sum := multiPlatformArchive(t, "dev.demo.x", "linux/amd64", "linux/arm64")
	var fetches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	work := t.TempDir()
	pin := writePin(t, work, map[string]string{"dev.demo.x": srv.URL + "/x.tar.gz#sha256=" + sum})
	out := filepath.Join(work, "extensions")
	bundle := func(target string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := cli.Run([]string{"extension", "bundle", pin, "--out", out, "--target", target}, &buf); err != nil {
			t.Fatalf("bundle %s: %v\n%s", target, err, buf.String())
		}
		return buf.String()
	}

	bundle("linux/amd64")
	if got := bundle("linux/amd64"); fetches != 1 || !strings.Contains(got, "up to date") {
		t.Fatalf("a current bundle was rebuilt (fetches = %d): %q", fetches, got)
	}
	bundle("linux/arm64")
	if fetches != 2 {
		t.Fatalf("another platform reused the bundle (fetches = %d)", fetches)
	}
	if err := os.WriteFile(filepath.Join(out, "dev.demo.x", "README.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle("linux/arm64")
	if fetches != 3 {
		t.Fatalf("a modified bundle was kept (fetches = %d)", fetches)
	}
	other := writePin(t, work, map[string]string{"dev.demo.x": srv.URL + "/y.tar.gz#sha256=" + sum})
	var buf bytes.Buffer
	if err := cli.Run([]string{"extension", "bundle", other, "--out", out, "--target", "linux/arm64"}, &buf); err != nil {
		t.Fatalf("bundle: %v\n%s", err, buf.String())
	}
	if fetches != 4 {
		t.Fatalf("a changed pin reused the bundle (fetches = %d)", fetches)
	}
}

// TestExtensionBundleOnly: each --only names one of the pin's ids and the
// bundle holds those alone; the others are never downloaded. An id the pin
// lacks is refused before anything is written.
func TestExtensionBundleOnly(t *testing.T) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	bodyX, sumX := multiPlatformArchive(t, "dev.demo.x", host)
	bodyY, sumY := multiPlatformArchive(t, "dev.demo.y", host)
	fetched := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched[r.URL.Path] = true
		if r.URL.Path == "/y.tar.gz" {
			_, _ = w.Write(bodyY)
			return
		}
		_, _ = w.Write(bodyX)
	}))
	defer srv.Close()

	work := t.TempDir()
	pin := writePin(t, work, map[string]string{
		"dev.demo.x": srv.URL + "/x.tar.gz#sha256=" + sumX,
		"dev.demo.y": srv.URL + "/y.tar.gz#sha256=" + sumY,
	})
	out := filepath.Join(work, "extensions")

	var buf bytes.Buffer
	err := cli.Run([]string{"extension", "bundle", pin, "--out", out, "--only", "dev.demo.z"}, &buf)
	if err == nil || !strings.Contains(err.Error(), "--only dev.demo.z: "+pin+" does not pin it") {
		t.Fatalf("err = %v, want the unknown id refused", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("a refused bundle wrote %s (stat err = %v)", out, err)
	}

	if err := cli.Run([]string{"extension", "bundle", pin, "--out", out, "--only", "dev.demo.x"}, &buf); err != nil {
		t.Fatalf("bundle: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(filepath.Join(out, "dev.demo.x", "extension.json")); err != nil {
		t.Errorf("dev.demo.x is not bundled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "dev.demo.y")); !os.IsNotExist(err) {
		t.Errorf("dev.demo.y is bundled without --only naming it (stat err = %v)", err)
	}
	if fetched["/y.tar.gz"] {
		t.Error("dev.demo.y was downloaded")
	}
	lock, err := os.ReadFile(filepath.Join(out, "extensions.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(lock), "dev.demo.y") {
		t.Errorf("the lock pins dev.demo.y:\n%s", lock)
	}

	// The same --only again finds the bundle current.
	buf.Reset()
	if err := cli.Run([]string{"extension", "bundle", pin, "--out", out, "--only", "dev.demo.x"}, &buf); err != nil {
		t.Fatalf("second bundle: %v", err)
	}
	if !strings.Contains(buf.String(), "is up to date") {
		t.Errorf("second bundle said %q, want it up to date", buf.String())
	}
}
