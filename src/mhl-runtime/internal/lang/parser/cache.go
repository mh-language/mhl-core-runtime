package parser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/usercache"
)

// CacheEnv names the directory where ParseCached keeps the programs it
// parsed, so that the next run (another process) of the same binary reads a
// source it already parsed instead of parsing it again. "off" (or an empty
// value) turns it off. Unset, it is <user cache dir>/mhl/parse, except under
// `go test`, where it is off unless set.
const CacheEnv = "MHL_PARSE_CACHE"

// cacheRecordVersion changes when a record's meaning does: an older record is
// then a miss.
const cacheRecordVersion = 1

// cacheTTL is how long a record is kept after it was written. One still read
// that old is written again by the run that finds it gone.
var cacheTTL = 30 * 24 * time.Hour

// cacheRecord is what a record holds: the program Parse returned.
type cacheRecord struct {
	Version int          `json:"version"`
	Program *ast.Program `json:"program"`
}

// parseUncached is Parse; a test counts the parses through it.
var parseUncached = Parse

// ParseCached is Parse for a source read from the file at path, through the
// directory CacheEnv names. A record is named by hashes of this binary, the
// file's path and the source, so it is used only for these exact bytes, by
// the binary that wrote it, and a stale one can never be read: an edit or
// another build of mhl is another record. When it is written, the records
// of the file's earlier contents, by the same binary, are removed. It is read
// only when this user owns it and no one else can write it
// (usercache.Trusted). A source that fails to parse is never recorded, nor
// one that is not valid UTF-8, which JSON cannot carry.
//
// A program held only in memory (an encrypted workflows pack) must be parsed
// with Parse: a record is a plain copy of the program, on disk.
func ParseCached(path, source string) (*ast.Program, error) {
	c, ok := cacheEntry(path, source)
	if !ok {
		return parseUncached(source)
	}
	if prog, ok := c.read(); ok {
		return prog, nil
	}
	prog, err := parseUncached(source)
	if err != nil {
		return nil, err
	}
	c.write(prog)
	return prog, nil
}

// cacheFile is where the record for one source of one file sits.
type cacheFile struct {
	dir  string
	slot string // sha256 of this binary and the file's path, shortened
	path string // dir/<slot>-<key>.json
}

func cacheEntry(path, source string) (cacheFile, bool) {
	if _, set := os.LookupEnv(CacheEnv); !set && underGoTest() {
		return cacheFile{}, false
	}
	dir, ok := usercache.Dir(CacheEnv, "parse")
	if !ok || !utf8.ValidString(source) {
		return cacheFile{}, false
	}
	id := binaryIdentity()
	if id == "" {
		return cacheFile{}, false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return cacheFile{}, false
	}
	slot := sha256.Sum256([]byte(id + "\x00" + abs))
	h := sha256.New()
	fmt.Fprintf(h, "mhl parse record %d\x00%s\x00", cacheRecordVersion, id)
	h.Write([]byte(source))
	c := cacheFile{dir: dir, slot: hex.EncodeToString(slot[:8])}
	c.path = filepath.Join(dir, c.slot+"-"+hex.EncodeToString(h.Sum(nil)[:16])+".json")
	return c, true
}

// underGoTest reports whether this is a `go test` binary, whose testing
// package registers its -test.* flags before any test runs. (testing.Testing
// says the same, but would link the testing package into mhl.)
func underGoTest() bool { return flag.Lookup("test.v") != nil }

// binaryIdentity tells this build of mhl from any other: where its
// executable is, its size and times, and the build information Go stamped
// into it. "" (no executable to stat) turns the cache off.
var binaryIdentity = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	info, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%d\x00%d\x00%s", exe, info.Size(), info.ModTime().UnixNano(), fileIdentity(info))
	if bi, ok := debug.ReadBuildInfo(); ok {
		fmt.Fprintf(&b, "\x00%s\x00%s\x00%s", bi.GoVersion, bi.Main.Path, bi.Main.Version)
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" || s.Key == "vcs.modified" || s.Key == "-ldflags" {
				fmt.Fprintf(&b, "\x00%s=%s", s.Key, s.Value)
			}
		}
	}
	return b.String()
})

// read returns the program the record keeps, if it is there, trusted and of
// this version.
func (c cacheFile) read() (*ast.Program, bool) {
	info, err := os.Lstat(c.path)
	if err != nil || !usercache.Trusted(info) {
		return nil, false
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		return nil, false
	}
	var rec cacheRecord
	if json.Unmarshal(b, &rec) != nil || rec.Version != cacheRecordVersion || rec.Program == nil {
		return nil, false
	}
	linkShared(rec.Program)
	return rec.Program, true
}

// agesPruned is set by the first write of a process, the one that also
// removes the records older than cacheTTL. Each write removes its own file's
// earlier records, by name; once per process is enough to look at every
// record's age (a directory `mhl serve` parses writes as many records as it
// has files).
var agesPruned atomic.Bool

// write records prog, then removes the file's earlier records and, once per
// process, every record older than cacheTTL. A failure only means no record.
func (c cacheFile) write(prog *ast.Program) {
	err := usercache.Write(c.dir, c.path, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(cacheRecord{Version: cacheRecordVersion, Program: prog})
	})
	if err != nil {
		return
	}
	ages := agesPruned.CompareAndSwap(false, true)
	usercache.Prune(c.dir, c.path, 0, func(_ string, e fs.DirEntry) bool {
		if strings.HasPrefix(e.Name(), c.slot+"-") {
			return true
		}
		if !ages {
			return false
		}
		info, err := e.Info()
		return err == nil && time.Since(info.ModTime()) > cacheTTL
	})
}

// linkShared makes the nodes Parse shares between two fields shared again in
// a program read back from a record, where each field got its own copy:
// a tool's Methods are its Members' methods (linkToolMethods), and an `on`
// hook's first parameter is the one its lambda binds (expandHooks). A pass
// that shares a node anew must link it here too; TestCacheRecordRoundTrip
// compares what is shared before and after a round trip.
func linkShared(prog *ast.Program) {
	linkToolMethods(prog)
	for _, decl := range prog.Decls {
		if decl == nil || decl.Pipeline == nil {
			continue
		}
		for _, m := range decl.Pipeline.Body {
			if m == nil || m.Prop == nil || !m.Prop.On || len(m.Prop.OnParams) == 0 {
				continue
			}
			if p := ast.BarePostfix(m.Prop.Value); p != nil && p.Primary != nil && p.Primary.Lambda != nil && len(p.Primary.Lambda.Params) > 0 {
				p.Primary.Lambda.Params[0] = m.Prop.OnParams[0]
			}
		}
	}
}

// linkToolMethods lists each tool's methods, in order, from its members.
func linkToolMethods(prog *ast.Program) {
	for _, decl := range prog.Decls {
		if decl == nil || decl.Tool == nil {
			continue
		}
		decl.Tool.Methods = nil
		for _, member := range decl.Tool.Members {
			if member.Method != nil {
				decl.Tool.Methods = append(decl.Tool.Methods, member.Method)
			}
		}
	}
}
