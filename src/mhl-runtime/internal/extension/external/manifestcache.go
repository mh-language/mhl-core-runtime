package external

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/usercache"
)

// manifestRecordVersion changes when a manifest record's meaning does (or
// what LoadManifest makes of a file): an older record is then a miss.
const manifestRecordVersion = 1

// manifestCacheSub is the directory, under the verification records', that
// holds the manifest records.
const manifestCacheSub = "manifests"

// loadManifestFile is LoadManifest; a test counts the loads through it.
var loadManifestFile = LoadManifest

// manifestRecord keeps what LoadManifest made of a manifest, with a stamp of
// every file it read: the manifest first, then its declarations_file if it
// names one.
type manifestRecord struct {
	Version  int         `json:"version"`
	Path     string      `json:"path"`
	Files    []fileStamp `json:"files"`
	Manifest *Manifest   `json:"manifest"`
}

// loadManifestCached is LoadManifest for the views that only read a
// manifest — discovery, which every run does, and the specs lint and the
// LSP check declarations against. An extension.mh manifest is parsed with
// the language's own grammar, which costs a run more than the rest of
// discovery together, and the same files are read again by every run. So,
// under VerifyCacheEnv's directory and on its terms (records of this user
// only, written once the files are settled, none at all with "off"), it
// keeps what LoadManifest returned, and hands it back while every file it
// read stamps as it did then. A manifest that fails to load is never
// recorded: its error is the one LoadManifest gives, every time. `mhl
// extension doctor`, `list`, install and bundle read the files themselves.
func loadManifestCached(path string) (*Manifest, error) {
	dir, ok := verifyCacheDir()
	if !ok {
		return loadManifestFile(path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return loadManifestFile(path)
	}
	dir = filepath.Join(dir, manifestCacheSub)
	recPath := filepath.Join(dir, manifestRecordKey(abs)+".json")
	if m, ok := readManifestRecord(recPath, abs); ok {
		m.dir = filepath.Dir(path)
		m.manifestPath = path
		return m, nil
	}

	start := time.Now()
	before, stampErr := stampPaths([]string{abs})
	m, err := loadManifestFile(path)
	if err != nil || stampErr != nil {
		return m, err
	}
	files := []string{abs}
	if m.DeclarationsFile != "" {
		decl := m.DeclarationsFile
		if !filepath.IsAbs(decl) {
			decl = filepath.Join(filepath.Dir(abs), decl)
		}
		files = append(files, decl)
	}
	// Read as stamped, and settled: anything else is loaded for this run only.
	after, err := stampPaths(files)
	if err != nil || after[0] != before[0] || !settled(after, start) {
		return m, nil
	}
	_ = writeManifestRecord(dir, recPath, manifestRecord{
		Version:  manifestRecordVersion,
		Path:     abs,
		Files:    after,
		Manifest: m,
	})
	return m, nil
}

// manifestRecordKey names the record of the manifest at abs.
func manifestRecordKey(abs string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s", manifestRecordVersion, abs)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// stampPaths stamps each file by its absolute path; it fails where stampOf
// does, so that no record stands for files the platform cannot stamp.
func stampPaths(paths []string) ([]fileStamp, error) {
	stamps := make([]fileStamp, 0, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		s, err := stampOf(p, info)
		if err != nil {
			return nil, err
		}
		stamps = append(stamps, s)
	}
	return stamps, nil
}

// readManifestRecord returns the manifest the record at path keeps for the
// manifest at abs, if the record is this user's own, is of this version and
// of abs, and every file it lists stamps now as it did when it was written.
func readManifestRecord(path, abs string) (*Manifest, bool) {
	info, err := os.Lstat(path)
	if err != nil || !usercache.Trusted(info) {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var rec manifestRecord
	if json.Unmarshal(b, &rec) != nil || rec.Version != manifestRecordVersion || rec.Path != abs ||
		rec.Manifest == nil || len(rec.Files) == 0 || rec.Files[0].Path != abs {
		return nil, false
	}
	paths := make([]string, len(rec.Files))
	for i, f := range rec.Files {
		paths[i] = f.Path
	}
	now, err := stampPaths(paths)
	if err != nil || !slices.Equal(now, rec.Files) {
		return nil, false
	}
	return rec.Manifest, true
}

// writeManifestRecord replaces the record at path, then drops records of
// manifests that are gone.
func writeManifestRecord(dir, path string, rec manifestRecord) error {
	if err := writeRecord(dir, path, rec); err != nil {
		return err
	}
	pruneRecords(dir, path, func(b []byte) bool {
		var rec manifestRecord
		if json.Unmarshal(b, &rec) != nil || rec.Version != manifestRecordVersion {
			return true
		}
		_, err := os.Stat(rec.Path)
		return errors.Is(err, fs.ErrNotExist)
	})
	return nil
}
