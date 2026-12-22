package external

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"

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
	problems []Problem

	mu   sync.Mutex
	exts []*External
}

// Load checks the files of every extension one of uses can resolve to against
// the hashes its lock entry pins, and drops from the set each one that does
// not match, returning what was wrong with it. Hashing reads a whole package,
// so it is done for what a program declares, once, and not for everything
// installed. An extension no use reaches stays in the set unchecked: its
// process still refuses to start before it is (External.process).
func (s *Set) Load(uses ...extension.Use) []Problem {
	s.mu.Lock()
	defer s.mu.Unlock()
	var problems []Problem
	s.exts = slices.DeleteFunc(s.exts, func(e *External) bool {
		if !slices.ContainsFunc(uses, e.serves) {
			return false
		}
		err := e.verify()
		if err == nil {
			return false
		}
		msg := err.Error()
		if e.origin == extension.OriginBundled {
			msg = "bundled: " + msg
		}
		problems = append(problems, Problem{ID: e.ID(), Message: msg})
		return true
	})
	return problems
}

// Extensions returns the resolved extensions as the generic interface, ready
// to register into a runtime registry.
func (s *Set) Extensions() []extension.Extension {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]extension.Extension, len(s.exts))
	for i, e := range s.exts {
		out[i] = e
	}
	return out
}

// Problems lists what Discover could not resolve. What Load refuses is
// returned by Load.
func (s *Set) Problems() []Problem { return s.problems }

// CloseAll gracefully shuts down every extension process. Safe to call once,
// at the end of a run.
func (s *Set) CloseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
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
// each only when its manifest is valid and its executable is there to run.
// Its files are not hashed here: Load does that, for the extensions a program
// uses. An extension on disk but in neither lock is ignored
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
		m, prob := resolveLocked(loadManifestCached, searchDirs(projectDir), id, entry)
		if prob != "" {
			set.problems = append(set.problems, Problem{ID: id, Message: prob})
			continue
		}
		set.exts = append(set.exts, newLocked(m, extension.OriginProject, entry))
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
		m, prob := resolveLocked(loadManifestCached, []string{dir}, id, entry)
		if prob != "" {
			set.problems = append(set.problems, Problem{ID: id, Message: "bundled: " + prob})
			continue
		}
		set.exts = append(set.exts, newLocked(m, extension.OriginBundled, entry))
	}
	return set, nil
}

// Inspect resolves every entry of the project's lock and of the bundle to a
// Status — sorted by id, the project's before a bundled one of the same id —
// checking every hash, without building an External or starting anything: the read-only view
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
		m, prob := resolveLocked(LoadManifest, dirs, id, lock.Extensions[id])
		if prob == "" {
			if err := verifyLocked(m, lock.Extensions[id], origin, true); err != nil {
				prob = err.Error()
			}
		}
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

// resolveLocked finds — in the first of dirs that has it — the extension for
// one lock entry and validates everything about it but its hashes
// (verifyLocked). It returns the loaded manifest (nil only when no manifest
// could be read) and an empty string on success, or a human-readable problem.
// It never spawns the process. load reads the manifest: loadManifestCached
// for a run, LoadManifest for `mhl extension list`/`doctor`.
func resolveLocked(load func(string) (*Manifest, error), dirs []string, id string, entry LockEntry) (*Manifest, string) {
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

	m, err := load(manifestPath)
	if err != nil {
		return nil, err.Error()
	}
	if m.ID != id {
		return m, fmt.Sprintf("manifest id %q does not match lock key %q", m.ID, id)
	}
	if entry.Version != "" && m.Version != entry.Version {
		return m, fmt.Sprintf("installed version %q does not match locked %q", m.Version, entry.Version)
	}
	if entry.SHA256 == "" {
		return m, "lock entry has no sha256"
	}

	exe := m.ExecutablePath()
	info, err := os.Stat(exe)
	if err != nil {
		return m, "executable not found: " + exe
	}
	if !executableMode(runtime.GOOS, info.Mode()) {
		return m, "executable is not executable: " + exe
	}
	return m, ""
}

// verifyLocked checks m's files against the hashes entry pins: the package's
// (without permission bits for a bundle's lock, see HashPackageContent), then
// the executable's. The package hash already covers an executable that is one
// of the files it read, so that one is hashed again only when both is set, to
// tell a lock whose two hashes disagree; an executable outside the package,
// or a lock with no package_sha256, always is.
func verifyLocked(m *Manifest, entry LockEntry, origin extension.Origin, both bool) error {
	exe := m.ExecutablePath()
	if entry.PackageSHA256 != "" {
		sum, files, err := hashPackage(m.dir, origin != extension.OriginBundled)
		if err != nil {
			return fmt.Errorf("hashing package: %w", err)
		}
		if sum != entry.PackageSHA256 {
			return errors.New("package sha256 does not match the lock (refusing changed package content)")
		}
		rel, err := filepath.Rel(m.dir, exe)
		if !both && err == nil && slices.Contains(files, filepath.ToSlash(rel)) {
			return nil
		}
	}
	sum, err := fileSHA256(exe)
	if err != nil {
		return fmt.Errorf("hashing executable: %w", err)
	}
	if sum != entry.SHA256 {
		return errors.New("executable sha256 does not match the lock (refusing to run a changed binary)")
	}
	return nil
}

// executableMode reports whether a file with mode can be run on goos. Windows
// runs any .exe and reports no execute bits (Go's FileMode there is 0666 or
// 0444), so only elsewhere does a missing one mean it won't run.
func executableMode(goos string, mode os.FileMode) bool {
	return goos == "windows" || mode&0o111 != 0
}
