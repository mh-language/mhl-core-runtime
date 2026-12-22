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
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// VerifyCacheEnv names the directory where a run records the extension
// packages it verified, so that the next run (another process) can skip
// hashing a package whose files have not changed since. "off" (or an empty
// value) turns the record off: every run hashes again. Unset, it is
// <user cache dir>/mhl/extension-checks.
const VerifyCacheEnv = "MHL_EXTENSION_VERIFY_CACHE"

// verifyRecordVersion changes when a record's meaning does: an older record
// is then a miss, never a pass.
const verifyRecordVersion = 1

// verifyCacheSettle is how long every file of a package must have been left
// unchanged before a verification is recorded. A file changed within the
// granularity of its filesystem's timestamps (a jiffy for Linux's coarse
// clock, a second or two for older filesystems) could change again without
// its change time moving; one this old cannot without the clock going back.
// A test shortens it.
var verifyCacheSettle = 2 * time.Second

// verifyHashes is verifyLocked; a test counts the hashes through it.
var verifyHashes = verifyLocked

// fileStamp is what the filesystem says about one file a verification read:
// its change time moves on every write, chmod, rename or link of the file and
// cannot be set back by its owner (unlike the modification time), and a file
// put in its place has another inode.
type fileStamp struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mode  uint32 `json:"mode"`
	MTime int64  `json:"mtime_ns"`
	CTime int64  `json:"ctime_ns"`
	Dev   uint64 `json:"dev"`
	Ino   uint64 `json:"ino"`
}

// verifyRecord says that the files listed, as stamped, matched the lock
// entry's hashes when a run of this user last read them.
type verifyRecord struct {
	Version       int         `json:"version"`
	Root          string      `json:"root"`
	Executable    string      `json:"executable"`
	PackageSHA256 string      `json:"package_sha256,omitempty"`
	SHA256        string      `json:"sha256"`
	Perms         bool        `json:"perms"`
	Files         []fileStamp `json:"files"`
}

// verifyLockedCached is verifyLocked for a run: it skips the hashes when a
// record shows that every file they would read is the one a run already
// verified against this same lock entry. Whoever can write the record could
// also rewrite the lock it stands in for (the project's, or the bundle's next
// to the runtime), and a change to any package file by anyone else moves its
// change time. `mhl extension doctor` and `list` never read the record.
func verifyLockedCached(m *Manifest, entry LockEntry, origin extension.Origin) error {
	dir, ok := verifyCacheDir()
	if !ok {
		return verifyHashes(m, entry, origin, false)
	}
	rec, err := newVerifyRecord(m, entry, origin)
	if err != nil {
		return verifyHashes(m, entry, origin, false)
	}
	path := filepath.Join(dir, rec.key()+".json")
	before, stampErr := stampVerified(m, entry)
	if stampErr == nil && readVerifyRecord(path, rec, before) {
		return nil
	}
	start := time.Now()
	if err := verifyHashes(m, entry, origin, false); err != nil {
		_ = os.Remove(path)
		return err
	}
	if stampErr != nil {
		return nil
	}
	// Read by the hash exactly as stamped, and settled: anything else is
	// verified for this run only.
	after, err := stampVerified(m, entry)
	if err != nil || !slices.Equal(before, after) || !settled(before, start) {
		return nil
	}
	rec.Files = before
	_ = writeVerifyRecord(dir, path, rec)
	return nil
}

// verifyCacheDir resolves VerifyCacheEnv; false means no record is read or
// written.
func verifyCacheDir() (string, bool) {
	if v, set := os.LookupEnv(VerifyCacheEnv); set {
		if v == "" || v == "off" {
			return "", false
		}
		abs, err := filepath.Abs(v)
		return abs, err == nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(base, "mhl", "extension-checks"), true
}

func newVerifyRecord(m *Manifest, entry LockEntry, origin extension.Origin) (verifyRecord, error) {
	root, err := filepath.Abs(m.dir)
	if err != nil {
		return verifyRecord{}, err
	}
	exe, err := filepath.Abs(m.ExecutablePath())
	if err != nil {
		return verifyRecord{}, err
	}
	return verifyRecord{
		Version:       verifyRecordVersion,
		Root:          root,
		Executable:    exe,
		PackageSHA256: entry.PackageSHA256,
		SHA256:        entry.SHA256,
		Perms:         origin != extension.OriginBundled,
	}, nil
}

// key names the record: one per package directory, executable and lock entry.
func (r verifyRecord) key() string {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00%s\x00%s\x00%s\x00%t", r.Version, r.Root, r.Executable, r.PackageSHA256, r.SHA256, r.Perms)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// stampVerified stamps every file verifyLocked reads for entry: the package's
// regular files, walked as hashPackage walks them (sorted, relative), when the
// entry pins a package hash, and the executable by its absolute path. It fails
// where hashPackage would, and where the platform has no change time or
// inode (stampOf), so that no record stands for such a package.
func stampVerified(m *Manifest, entry LockEntry) ([]fileStamp, error) {
	var stamps []fileStamp
	if entry.PackageSHA256 != "" {
		root := m.dir
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == root || d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("package contains a link or special file %s", path)
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			s, err := stampOf(filepath.ToSlash(rel), info)
			if err != nil {
				return err
			}
			stamps = append(stamps, s)
			return nil
		})
		if err != nil {
			return nil, err
		}
		slices.SortFunc(stamps, func(a, b fileStamp) int { return strings.Compare(a.Path, b.Path) })
	}
	exe, err := filepath.Abs(m.ExecutablePath())
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	s, err := stampOf(exe, info)
	if err != nil {
		return nil, err
	}
	return append(stamps, s), nil
}

// settled reports whether every file was last changed verifyCacheSettle
// before start.
func settled(stamps []fileStamp, start time.Time) bool {
	limit := start.Add(-verifyCacheSettle).UnixNano()
	for _, s := range stamps {
		if s.CTime >= limit {
			return false
		}
	}
	return true
}

// readVerifyRecord reports whether the record at path vouches for want's
// lock entry with exactly the files stamped now. A record another user could
// have written (not ours, or writable by others) vouches for nothing.
func readVerifyRecord(path string, want verifyRecord, stamps []fileStamp) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !ownedByUser(info) || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var got verifyRecord
	if json.Unmarshal(b, &got) != nil {
		return false
	}
	return got.Version == want.Version && got.Root == want.Root && got.Executable == want.Executable &&
		got.PackageSHA256 == want.PackageSHA256 && got.SHA256 == want.SHA256 && got.Perms == want.Perms &&
		slices.Equal(got.Files, stamps)
}

// writeVerifyRecord replaces the record at path, then drops records of
// packages that are gone.
func writeVerifyRecord(dir, path string, rec verifyRecord) error {
	if err := writeRecord(dir, path, rec); err != nil {
		return err
	}
	pruneRecords(dir, path, func(b []byte) bool {
		var rec verifyRecord
		if json.Unmarshal(b, &rec) != nil || rec.Version != verifyRecordVersion {
			return true
		}
		_, err := os.Stat(rec.Root)
		return errors.Is(err, fs.ErrNotExist)
	})
	return nil
}

// writeRecord replaces the record at path with v, atomically, readable and
// writable by this user only.
func writeRecord(dir, path string, v any) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// verifyPruneScan caps how many records one write looks at.
const verifyPruneScan = 256

// pruneRecords removes the records of dir but keep that gone says stand for
// files no longer there (or are no record it can read), and temporary files
// a crashed write left behind. It runs only after a record is written, which
// is after a full hash or load: never on a run a record saved.
func pruneRecords(dir, keep string, gone func(record []byte) bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for i, e := range entries {
		if i == verifyPruneScan {
			return
		}
		path := filepath.Join(dir, e.Name())
		if path == keep || !e.Type().IsRegular() {
			continue
		}
		if strings.HasPrefix(e.Name(), ".record-") {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(path)
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if b, err := os.ReadFile(path); err == nil && gone(b) {
			_ = os.Remove(path)
		}
	}
}
