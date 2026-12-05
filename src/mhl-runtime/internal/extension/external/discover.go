package external

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// LockPath is the project-relative path to the extension lock file.
const LockPath = ".mhl/extensions.lock"

// Problem is one thing wrong with an installed/locked extension — surfaced by
// `mhl extension doctor` and by Discover so a bad extension is reported, not
// silently skipped.
type Problem struct {
	ID      string
	Message string
}

// Set is the collection of external extensions resolved for one runtime
// invocation. It owns the extension processes; CloseAll shuts them down.
type Set struct {
	exts     []*External
	problems []Problem
}

// Extensions returns the resolved extensions as the generic interface, ready
// to register into a runtime registry.
func (s *Set) Extensions() []extension.Extension {
	out := make([]extension.Extension, len(s.exts))
	for i, e := range s.exts {
		out[i] = e
	}
	return out
}

// Problems lists what could not be loaded.
func (s *Set) Problems() []Problem { return s.problems }

// CloseAll gracefully shuts down every extension process. Safe to call once,
// at the end of a run.
func (s *Set) CloseAll() {
	for _, e := range s.exts {
		_ = e.Close()
	}
}

// searchDirs is where an extension id is looked up, in order: the project's
// own vendored dir first, then the user-global install dir.
func searchDirs(projectDir string) []string {
	dirs := []string{filepath.Join(projectDir, ".mhl", "extensions")}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".mhl", "extensions"))
	}
	return dirs
}

// Status is one lock entry's resolution outcome — for `mhl extension
// list`/`doctor`, which never spawn a process. Origin says which lock it
// comes from: the project's, or the bundle shipped with the runtime. A
// bundled entry the project also locks is Shadowed: the project's wins and
// the bundled one is not loaded.
type Status struct {
	ID       string
	Version  string
	Kinds    []string
	Manifest string
	OK       bool
	Problem  string
	Origin   extension.Origin
	Shadowed bool
}

// Discover returns a Set with one External per extension the project locked
// in projectDir/.mhl/extensions.lock (extension.OriginProject) and per
// extension bundled with the runtime (BundledDir, extension.OriginBundled) —
// each only when its manifest is valid and its executable hashes to the
// pinned sha256. An extension on disk but in neither lock is ignored
// (explicit allow-list). A bundled extension whose id the project also locks
// is skipped: the project's pin wins, even when that entry is broken (it is
// then reported, never silently swapped for the bundled one). An entry that
// can't be resolved is recorded as a Problem, not an error — one bad entry
// never blocks the rest.
func Discover(projectDir string) (*Set, error) {
	lock, err := LoadLock(filepath.Join(projectDir, LockPath))
	if err != nil {
		return nil, err
	}

	set := &Set{}
	for id, entry := range lock.Extensions {
		m, prob := resolveLocked(searchDirs(projectDir), id, entry, HashPackage)
		if prob != "" {
			set.problems = append(set.problems, Problem{ID: id, Message: prob})
			continue
		}
		set.exts = append(set.exts, newWithOrigin(m, extension.OriginProject))
	}

	dir, ok := BundledDir()
	if !ok {
		return set, nil
	}
	bundle, err := LoadLock(filepath.Join(dir, BundleLockName))
	if err != nil {
		set.problems = append(set.problems, Problem{ID: dir, Message: "bundled extensions: " + err.Error()})
		return set, nil
	}
	for id, entry := range bundle.Extensions {
		if _, locked := lock.Extensions[id]; locked {
			continue
		}
		m, prob := resolveLocked([]string{dir}, id, entry, HashPackageContent)
		if prob != "" {
			set.problems = append(set.problems, Problem{ID: id, Message: "bundled: " + prob})
			continue
		}
		set.exts = append(set.exts, newWithOrigin(m, extension.OriginBundled))
	}
	return set, nil
}

// Inspect resolves every entry of the project's lock and of the bundle to a
// Status — sorted by id, the project's before a bundled one of the same id —
// without building an External or starting anything: the read-only view
// `mhl extension list`/`doctor` print.
func Inspect(projectDir string) ([]Status, error) {
	lock, err := LoadLock(filepath.Join(projectDir, LockPath))
	if err != nil {
		return nil, err
	}
	out := inspectLock(lock, searchDirs(projectDir), extension.OriginProject)

	if dir, ok := BundledDir(); ok {
		bundle, err := LoadLock(filepath.Join(dir, BundleLockName))
		if err != nil {
			return nil, fmt.Errorf("bundled extensions: %w", err)
		}
		for _, st := range inspectLock(bundle, []string{dir}, extension.OriginBundled) {
			_, st.Shadowed = lock.Extensions[st.ID]
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func inspectLock(lock *Lock, dirs []string, origin extension.Origin) []Status {
	ids := make([]string, 0, len(lock.Extensions))
	for id := range lock.Extensions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]Status, 0, len(ids))
	for _, id := range ids {
		hash := HashPackage
		if origin == extension.OriginBundled {
			hash = HashPackageContent
		}
		m, prob := resolveLocked(dirs, id, lock.Extensions[id], hash)
		st := Status{ID: id, OK: prob == "", Problem: prob, Origin: origin}
		if m != nil {
			st.Version = m.Version
			st.Manifest = m.manifestPath
			for _, d := range m.Declares {
				st.Kinds = append(st.Kinds, d.Kind)
			}
		}
		out = append(out, st)
	}
	return out
}

// resolveLocked finds — in the first of dirs that has it — and fully
// validates the extension for one lock entry, checking its PackageSHA256 with
// hashPackage (HashPackage for a project lock, HashPackageContent for a
// bundle's). It returns the loaded manifest (nil only when no manifest could
// be read) and an empty string on success, or a human-readable problem. It
// never spawns the process.
func resolveLocked(dirs []string, id string, entry LockEntry, hashPackage func(string) (string, error)) (*Manifest, string) {
	var manifestPath string
	for _, dir := range dirs {
		if p, ok := FindManifestFile(filepath.Join(dir, id)); ok {
			manifestPath = p
			break
		}
	}
	if manifestPath == "" {
		return nil, "locked but not installed (no extension.json, extension.mh or extension.mhl in any search dir)"
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		return nil, err.Error()
	}
	if m.ID != id {
		return m, fmt.Sprintf("manifest id %q does not match lock key %q", m.ID, id)
	}
	if entry.Version != "" && m.Version != entry.Version {
		return m, fmt.Sprintf("installed version %q does not match locked %q", m.Version, entry.Version)
	}
	if entry.PackageSHA256 != "" {
		sum, err := hashPackage(filepath.Dir(manifestPath))
		if err != nil {
			return m, "hashing package: " + err.Error()
		}
		if sum != entry.PackageSHA256 {
			return m, "package sha256 does not match the lock (refusing changed package content)"
		}
	}

	exe := m.ExecutablePath()
	info, err := os.Stat(exe)
	if err != nil {
		return m, "executable not found: " + exe
	}
	if !executableMode(runtime.GOOS, info.Mode()) {
		return m, "executable is not executable: " + exe
	}
	sum, err := fileSHA256(exe)
	if err != nil {
		return m, "hashing executable: " + err.Error()
	}
	if entry.SHA256 == "" {
		return m, "lock entry has no sha256"
	}
	if sum != entry.SHA256 {
		return m, "executable sha256 does not match the lock (refusing to run a changed binary)"
	}
	return m, ""
}

// executableMode reports whether a file with mode can be run on goos. Windows
// runs any .exe and reports no execute bits (Go's FileMode there is 0666 or
// 0444), so only elsewhere does a missing one mean it won't run.
func executableMode(goos string, mode os.FileMode) bool {
	return goos == "windows" || mode&0o111 != 0
}
