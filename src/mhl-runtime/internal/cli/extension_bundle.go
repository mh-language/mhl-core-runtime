package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
)

// bundlePin is the file that names the extensions to bundle: id → source,
// the format of the runtime's official list
// (internal/extension/official/extensions.json, which `make bundle` reads). A
// source is an archive URL with its `#sha256=` (what a release pins), or a
// local package directory relative to the pin file (a development build).
type bundlePin struct {
	Extensions map[string]string `json:"extensions"`
}

const bundleUsage = "usage: mhl extension bundle <pin.json> --out <dir> [--target <goos>/<goarch>] [--only <id> ...] [--allow-unofficial]"

// extensionBundle materializes a pin file into a bundled-extensions directory
// for one platform: <out>/<id>/ per extension (its manifest, README and only
// that platform's binary) plus <out>/extensions.lock pinning each executable
// and package by sha256 — the layout external.BundledDir finds next to the
// mhl binary. It is a packaging step (release archives, the studio sidecar,
// the VS Code bin/), not something a project runs: a project locks what it
// needs with `mhl extension install`.
//
// The directory is built aside and swapped in whole; an existing --out that
// isn't a bundle (no extensions.lock) is refused rather than replaced, and one
// that already is this pin's bundle for the target is left as is
// (bundleCurrent). An empty pin removes the bundle: the runtime then ships
// none. Each --only names one of the pin's ids, and the bundle then holds
// those alone: `make test` bundles the official list's mhl.mcp and mhl.a2a,
// the packages its tests run, out of the eight it pins. An `mhl.*` id
// follows install's rule (checkReservedID): from an archive, only the one the
// official list pins, unless --allow-unofficial; from a directory, with a
// warning; either exception is marked unofficial in the bundle lock.
func extensionBundle(args []string, out io.Writer) error {
	var pinPath, outDir string
	var only []string
	allowUnofficial := false
	goos, goarch := runtime.GOOS, runtime.GOARCH
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--out" && i+1 < len(args):
			i++
			outDir = args[i]
		case a == "--only" && i+1 < len(args):
			i++
			only = append(only, args[i])
		case a == allowUnofficialFlag:
			allowUnofficial = true
		case a == "--target" && i+1 < len(args):
			i++
			var ok bool
			if goos, goarch, ok = strings.Cut(args[i], "/"); !ok || goos == "" || goarch == "" {
				return fmt.Errorf("--target %q: want <goos>/<goarch>, e.g. linux/amd64", args[i])
			}
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q\n%s", a, bundleUsage)
		case pinPath == "":
			pinPath = a
		default:
			return fmt.Errorf("unexpected argument %q\n%s", a, bundleUsage)
		}
	}
	if pinPath == "" || outDir == "" {
		return fmt.Errorf("%s", bundleUsage)
	}

	raw, err := os.ReadFile(pinPath)
	if err != nil {
		return err
	}
	var pin bundlePin
	if err := json.Unmarshal(raw, &pin); err != nil {
		return fmt.Errorf("%s: %w", pinPath, err)
	}
	if len(only) > 0 {
		picked := make(map[string]string, len(only))
		for _, id := range only {
			source, ok := pin.Extensions[id]
			if !ok {
				return fmt.Errorf("--only %s: %s does not pin it", id, pinPath)
			}
			picked[id] = source
		}
		pin.Extensions = picked
	}
	// The `mhl.*` reservation comes first, so a current bundle (bundleCurrent)
	// cannot skip it; bundleOne repeats it for the warning.
	for id, source := range pin.Extensions {
		if as, ok := parseArchiveSource(source); ok {
			if _, err := checkReservedID(id, reservedSource{remote: true, sha256: as.SHA256}, allowUnofficial, io.Discard); err != nil {
				return fmt.Errorf("bundling %s: %w", id, err)
			}
		}
	}
	if err := checkBundleTarget(outDir); err != nil {
		return err
	}

	if len(pin.Extensions) == 0 {
		if err := os.RemoveAll(outDir); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s pins no extensions: no bundle at %s\n", pinPath, outDir)
		return nil
	}
	if bundleCurrent(pin, outDir, goos, goarch) {
		fmt.Fprintf(out, "%s is up to date for %s/%s\n", outDir, goos, goarch)
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(outDir), 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(outDir), "."+filepath.Base(outDir)+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// MkdirTemp makes it 0700; renamed into place, that would hide the bundle
	// from every other user of a release extracted as root.
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}

	ids := make([]string, 0, len(pin.Extensions))
	for id := range pin.Extensions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	lock := &external.Lock{Extensions: map[string]external.LockEntry{}}
	for _, id := range ids {
		entry, err := bundleOne(id, pin.Extensions[id], filepath.Dir(pinPath), stage, goos, goarch, allowUnofficial, out)
		if err != nil {
			return fmt.Errorf("bundling %s: %w", id, err)
		}
		lock.Extensions[id] = entry
	}
	if err := lock.Save(filepath.Join(stage, external.BundleLockName)); err != nil {
		return err
	}

	if err := os.RemoveAll(outDir); err != nil {
		return err
	}
	if err := os.Rename(stage, outDir); err != nil {
		return err
	}
	fmt.Fprintf(out, "bundled %d extension(s) for %s/%s into %s\n", len(ids), goos, goarch, outDir)
	return nil
}

// checkBundleTarget refuses to replace a non-empty directory that isn't a
// bundle, so a mistyped --out can't wipe something else.
func checkBundleTarget(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) || (err == nil && len(entries) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, external.BundleLockName)); err != nil {
		return fmt.Errorf("%s is not empty and holds no %s: refusing to replace it", dir, external.BundleLockName)
	}
	return nil
}

// bundleCurrent reports whether outDir already is the pin's bundle for
// goos/goarch, untouched, so rebuilding a distribution (the studio runs this
// on every `tauri dev`) needn't download it again: the lock names exactly the
// pinned ids and sources, and each package holds that platform's binary with
// the locked executable and package hashes. Only archives pinned by sha256
// qualify; a package directory can change behind the same path.
func bundleCurrent(pin bundlePin, outDir, goos, goarch string) bool {
	lock, err := external.LoadLock(filepath.Join(outDir, external.BundleLockName))
	if err != nil || len(lock.Extensions) != len(pin.Extensions) {
		return false
	}
	for id, source := range pin.Extensions {
		as, ok := parseArchiveSource(source)
		if !ok || as.SHA256 == "" {
			return false
		}
		entry, ok := lock.Extensions[id]
		if !ok || entry.Source != source {
			return false
		}
		// A lock that marks the package otherwise than the `mhl.*` rule does
		// (one written before the rule) is rebuilt.
		if want := strings.HasPrefix(id, officialPrefix) && !isOfficialArchive(id, as.SHA256); entry.Unofficial != want {
			return false
		}
		dir := filepath.Join(outDir, id)
		manifestPath, ok := external.FindManifestFile(dir)
		if !ok {
			return false
		}
		m, err := external.LoadManifest(manifestPath)
		if err != nil || m.ID != id {
			return false
		}
		exeRel, err := m.ExecutableRelFor(goos, goarch)
		if err != nil {
			return false
		}
		if sum, err := external.HashFile(filepath.Join(dir, exeRel)); err != nil || sum != entry.SHA256 {
			return false
		}
		if sum, err := external.HashPackageContent(dir); err != nil || sum != entry.PackageSHA256 {
			return false
		}
	}
	return true
}

// bundleOne fetches one pinned extension and vendors it, for goos/goarch,
// into stage/<id>, returning its lock entry.
func bundleOne(id, source, pinDir, stage, goos, goarch string, allowUnofficial bool, out io.Writer) (external.LockEntry, error) {
	src := source
	var unofficial bool
	if as, ok := parseArchiveSource(source); ok {
		if as.SHA256 == "" {
			return external.LockEntry{}, fmt.Errorf("%s: a bundled archive must be pinned with #sha256=<hex>", source)
		}
		// The pinned id is the package's (checked below), so the reservation
		// applies before anything is downloaded.
		var err error
		if unofficial, err = checkReservedID(id, reservedSource{remote: true, sha256: as.SHA256}, allowUnofficial, out); err != nil {
			return external.LockEntry{}, err
		}
		dir, cleanup, err := fetchArchiveSource(context.Background(), as, out)
		if err != nil {
			return external.LockEntry{}, err
		}
		defer cleanup()
		src = dir
	} else {
		if !filepath.IsAbs(src) {
			src = filepath.Join(pinDir, src)
		}
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			return external.LockEntry{}, fmt.Errorf("%q is neither an archive URL (….tar.gz / .zip#sha256=hex) nor a package directory", source)
		}
		unofficial, _ = checkReservedID(id, reservedSource{}, allowUnofficial, out) // a directory is never refused
	}

	manifestPath, ok := external.FindManifestFile(src)
	if !ok {
		return external.LockEntry{}, fmt.Errorf("no extension.json, extension.mh or extension.mhl in %s", source)
	}
	m, err := external.LoadManifest(manifestPath)
	if err != nil {
		return external.LockEntry{}, err
	}
	if m.ID != id {
		return external.LockEntry{}, fmt.Errorf("the package's id is %q, not the pinned %q", m.ID, id)
	}
	exeRel, err := m.ExecutableRelFor(goos, goarch)
	if err != nil {
		return external.LockEntry{}, err
	}

	// Only what a release archive holds (manifest, declarations, README, licenses) and
	// the one binary — never a package directory's sources or build files.
	dest := filepath.Join(stage, id)
	if err := installHostBinary(src, dest, m, exeRel); err != nil {
		return external.LockEntry{}, err
	}
	sum, err := external.HashFile(filepath.Join(dest, exeRel))
	if err != nil {
		return external.LockEntry{}, err
	}
	// HashPackageContent: the bundle is checked on other machines, where the
	// same bytes can carry other permission bits (Windows, a VSIX).
	packageSum, err := external.HashPackageContent(dest)
	if err != nil {
		return external.LockEntry{}, err
	}
	fmt.Fprintf(out, "%s %s: %s\n", id, m.Version, filepath.ToSlash(exeRel))
	return external.LockEntry{Version: m.Version, SHA256: sum, PackageSHA256: packageSum, Source: source, Unofficial: unofficial}, nil
}
