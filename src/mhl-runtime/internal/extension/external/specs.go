package external

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// This file is the read-only, file-relative view of which extension serves a
// kind — for lint and the LSP, which are handed the path of a buffer, never a
// project dir, and must not start or hash-check anything. It follows the
// Registry's precedence (the project's lock, then the bundle shipped with the
// runtime, then the built-ins), so what an editor completes is what `mhl run`
// will bind.

// ProjectRoot walks upward from filePath's directory looking for a
// .mhl/extensions.lock — the file `mhl extension install` writes — stopping at
// the first ancestor that has one, or at the filesystem root ("", false). The
// runtime resolves a project relative to its working directory instead; an
// editor only knows the path of the open buffer.
func ProjectRoot(filePath string) (string, bool) {
	dir := filepath.Dir(filePath)
	for {
		if _, err := os.Stat(filepath.Join(dir, LockPath)); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// Provider is one extension able to serve a kind — a candidate for an
// `extension <kind> <Name> from "<id>"` clause.
type Provider struct {
	ID      string
	Version string
	Origin  extension.Origin
}

// candidate is one extension visible from a file, with its specs.
type candidate struct {
	Provider
	specs []extension.DeclarationSpec
}

func (c candidate) spec(kind string) (extension.DeclarationSpec, bool) {
	for _, s := range c.specs {
		if s.Kind == kind {
			return s, true
		}
	}
	return extension.DeclarationSpec{}, false
}

// candidates lists what a declaration in filePath can be served by, most
// explicit origin first: the project's locked extensions (if filePath is in a
// project), the bundled ones the project doesn't lock, and the built-ins whose
// id neither replaces. An entry whose manifest doesn't load is left out.
func candidates(filePath string) []candidate {
	var out []candidate
	seen := map[string]bool{}

	if root, ok := ProjectRoot(filePath); ok {
		if lock, err := LoadLock(filepath.Join(root, LockPath)); err == nil {
			out = append(out, lockCandidates(lock, searchDirs(root), extension.OriginProject, seen)...)
		}
	}
	if dir, ok := BundledDir(); ok {
		if lock, err := LoadLock(filepath.Join(dir, BundleLockName)); err == nil {
			out = append(out, lockCandidates(lock, []string{dir}, extension.OriginBundled, seen)...)
		}
	}
	for _, ext := range extension.Builtins() {
		if seen[ext.ID()] {
			continue
		}
		out = append(out, candidate{
			Provider: Provider{ID: ext.ID(), Version: ext.Version(), Origin: extension.OriginBuiltin},
			specs:    ext.Declarations(),
		})
	}
	return out
}

// lockCandidates reads each id of lock not already seen, from the first of
// dirs holding its manifest, sorted by id, and marks it seen — even when its
// manifest fails to load, so a broken pin still shadows the less explicit
// copies the way Discover does.
func lockCandidates(lock *Lock, dirs []string, origin extension.Origin, seen map[string]bool) []candidate {
	ids := make([]string, 0, len(lock.Extensions))
	for id := range lock.Extensions {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	var out []candidate
	for _, id := range ids {
		seen[id] = true
		m, ok := installedManifest(dirs, id)
		if !ok {
			continue
		}
		out = append(out, candidate{
			Provider: Provider{ID: id, Version: lock.Extensions[id].Version, Origin: origin},
			specs:    m.Declares,
		})
	}
	return out
}

// installedManifest loads id's manifest from the first of dirs that has one.
func installedManifest(dirs []string, id string) (*Manifest, bool) {
	for _, dir := range dirs {
		path, ok := FindManifestFile(filepath.Join(dir, id))
		if !ok {
			continue
		}
		m, err := loadManifestCached(path)
		return m, err == nil
	}
	return nil, false
}

// SpecFor returns the spec of the extension that would serve an
// `extension <kind> <Name> [from "<provider>"]` declaration written in
// filePath. With a provider, it is that id's (the most explicit copy of it).
// Without one, it is the only extension of the most explicit origin serving
// kind; ok is false when nothing serves kind or that origin has several (the
// ambiguity the runtime rejects).
func SpecFor(filePath, kind, provider string) (extension.DeclarationSpec, bool) {
	cands := candidates(filePath)
	if provider != "" {
		for _, c := range cands {
			if c.ID == provider {
				return c.spec(kind)
			}
		}
		return extension.DeclarationSpec{}, false
	}
	for _, origin := range []extension.Origin{extension.OriginProject, extension.OriginBundled, extension.OriginBuiltin} {
		var (
			found   extension.DeclarationSpec
			matches int
		)
		for _, c := range cands {
			if c.Origin != origin {
				continue
			}
			if s, ok := c.spec(kind); ok {
				found = s
				matches++
			}
		}
		if matches > 0 {
			return found, matches == 1
		}
	}
	return extension.DeclarationSpec{}, false
}

// HasProvider reports whether an extension with id is visible from filePath
// — locked, bundled or built-in — whatever kind it serves.
func HasProvider(filePath, id string) bool {
	for _, c := range candidates(filePath) {
		if c.ID == id {
			return true
		}
	}
	return false
}

// Providers lists, sorted by id, every extension visible from filePath that
// serves kind — locked, bundled or built-in: what `from "<id>"` may name.
func Providers(filePath, kind string) []Provider {
	var out []Provider
	for _, c := range candidates(filePath) {
		if _, ok := c.spec(kind); ok {
			out = append(out, c.Provider)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
