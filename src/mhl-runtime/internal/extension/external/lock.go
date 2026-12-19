package external

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Lock is the parsed .mhl/extensions.lock. It is the project's explicit
// allow-list: an extension present on disk but absent here does not load.
// Version 1 pins only the executable; version 2 additionally pins the whole
// materialized package tree.
type Lock struct {
	LockfileVersion int                  `json:"lockfile_version,omitempty"`
	Extensions      map[string]LockEntry `json:"extensions"`
}

// LockEntry pins one extension. Version and SHA256 are always set. PackageSHA256
// is required by lockfile version 2 and covers every regular file in the
// materialized package: HashPackage in a project lock, HashPackageContent in a
// bundle's (BundleLockName), which runs on other machines than the one that
// wrote it. Source and Commit are recorded only for an extension installed from a git remote
// (`mhl extension install <url>[//<subdir>][#<ref>]`): Source is the spec as
// given, Commit is the 40-hex commit it resolved to — together they make a
// git install auditable and reproducible. A local-directory install leaves
// both empty, and an older lock without them still loads unchanged.
// Unofficial marks a package whose id is in the official packages' `mhl.*`
// namespace but which is not the archive the runtime's official list pins: a
// local development build, or a remote one installed with
// --allow-unofficial.
type LockEntry struct {
	Version       string `json:"version"`
	SHA256        string `json:"sha256"`
	PackageSHA256 string `json:"package_sha256,omitempty"`
	Source        string `json:"source,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Unofficial    bool   `json:"unofficial,omitempty"`
}

// LoadLock reads path. A missing file is not an error — it means "this
// project uses no external extensions" and yields an empty Lock.
func LoadLock(path string) (*Lock, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &Lock{Extensions: map[string]LockEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if l.Extensions == nil {
		l.Extensions = map[string]LockEntry{}
	}
	if l.LockfileVersion > 2 {
		return nil, fmt.Errorf("%s: unsupported lockfile version %d", path, l.LockfileVersion)
	}
	if l.LockfileVersion == 2 {
		for id, entry := range l.Extensions {
			if entry.PackageSHA256 == "" {
				return nil, fmt.Errorf("%s: extension %q has no package_sha256", path, id)
			}
		}
	}
	return &l, nil
}

// Save writes the lock to path, pretty-printed and newline-terminated,
// creating the parent directory if needed.
func (l *Lock) Save(path string) error {
	l.NormalizeVersion()
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// HashExecutable returns the lowercase hex sha256 of the manifest's
// executable — the value that goes in a lock entry's "sha256".
func HashExecutable(m *Manifest) (string, error) {
	return fileSHA256(m.ExecutablePath())
}

// HashFile returns the lowercase hex sha256 of the file at path — a lock
// entry's "sha256" for an executable that isn't the host's (a bundle built
// for another platform), where HashExecutable can't resolve it.
func HashFile(path string) (string, error) { return fileSHA256(path) }

// fileSHA256 returns the lowercase hex sha256 of the file at path.
func fileSHA256(path string) (string, error) {
	h := sha256.New()
	if err := copyFile(h, path); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashPackage returns the SHA-256 of a materialized extension package. Its
// canonical input is each regular file's slash-separated relative path,
// permission bits, and bytes in lexical path order. Links and special files
// are rejected so a package's digest cannot depend on content outside its root.
func HashPackage(root string) (string, error) {
	sum, _, err := hashPackage(root, true)
	return sum, err
}

// HashPackageContent is HashPackage without the permission bits: the package
// hash of a bundle lock. A bundle is written on one machine (a release build)
// and checked on others, where the same bytes can carry other bits — Windows
// reports every file as 0666 or 0444, a VSIX or an extraction under another
// umask may change them. Whether the executable can run is checked apart
// (executableMode).
func HashPackageContent(root string) (string, error) {
	sum, _, err := hashPackage(root, false)
	return sum, err
}

// hashPackage also returns the files the digest covers, slash-separated and
// relative to root. They are streamed: an extension's binary is tens of
// megabytes, and a run would otherwise hold it in memory.
func hashPackage(root string, perms bool) (sum string, files []string, err error) {
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("package contains symlink %s", path)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("package contains non-regular file %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	}); err != nil {
		return "", nil, err
	}

	sort.Strings(files)
	h := sha256.New()
	for _, rel := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(path)
		if err != nil {
			return "", nil, err
		}
		header := rel + "\x00"
		if perms {
			header += strconv.FormatUint(uint64(info.Mode().Perm()), 8) + "\x00"
		}
		if _, err := io.WriteString(h, header+strconv.FormatInt(info.Size(), 10)+"\x00"); err != nil {
			return "", nil, err
		}
		if err := copyFile(h, path); err != nil {
			return "", nil, err
		}
		if _, err := io.WriteString(h, "\x00"); err != nil {
			return "", nil, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), files, nil
}

// copyFile writes the file at path to w.
func copyFile(w io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// IsV2 reports whether lock entries must include complete package hashes.
func (l *Lock) IsV2() bool { return l.LockfileVersion >= 2 }

// NormalizeVersion upgrades a lock being rewritten while preserving readable
// version 1 input until a mutating command supplies complete package hashes.
func (l *Lock) NormalizeVersion() {
	if l.LockfileVersion == 0 {
		l.LockfileVersion = 1
	}
	if l.LockfileVersion > 2 {
		return
	}
	for _, entry := range l.Extensions {
		if strings.TrimSpace(entry.PackageSHA256) == "" {
			return
		}
	}
	l.LockfileVersion = 2
}
