package cli

import (
	"fmt"
	"io"
	"strings"
)

// officialPrefix is the id namespace of the official packages
// (internal/extension/official). `mhl extension install` and `mhl extension
// bundle` take a package with such an id from a remote source (an archive or
// git URL) only when it is the archive the official list pins for that id:
// its #sha256= is the listed one, so its bytes are the official file,
// whatever URL serves it. Anything else from a remote is refused unless
// --allow-unofficial is given. A local directory (a development build: a
// package's smoke.sh, a contributor's checkout) is allowed with a warning.
// Either exception is recorded in the lock (LockEntry.Unofficial).
const officialPrefix = "mhl."

// allowUnofficialFlag lets a remote `mhl.*` package that is not the official
// archive through, marked unofficial in the lock.
const allowUnofficialFlag = "--allow-unofficial"

// reservedSource describes where a package comes from for checkReservedID.
type reservedSource struct {
	remote bool   // an archive or git URL, not a local directory
	sha256 string // an archive's #sha256= ("" for git, or an unpinned archive)
}

// checkReservedID applies the `mhl.*` reservation to the package id coming
// from src. It returns whether the lock must mark the package unofficial, and
// an error when a remote package is refused. Ids outside the namespace pass
// unmarked.
func checkReservedID(id string, src reservedSource, allowUnofficial bool, out io.Writer) (unofficial bool, err error) {
	if !strings.HasPrefix(id, officialPrefix) {
		return false, nil
	}
	if src.remote && isOfficialArchive(id, src.sha256) {
		return false, nil
	}
	switch {
	case !src.remote:
		fmt.Fprintf(out, "warning: %s is an official package id, here from a local directory (a development build): the lock marks it unofficial\n", id)
		return true, nil
	case allowUnofficial:
		fmt.Fprintf(out, "warning: %s is not the archive the official list pins (%s): the lock marks it unofficial\n", id, allowUnofficialFlag)
		return true, nil
	}
	if _, listed := officialSource(id); listed {
		return false, fmt.Errorf("%s: ids starting with %q are reserved for the official packages, and this is not the archive the official list pins; "+
			"install the official one with `mhl extension install %s`, or pass %s", id, officialPrefix, id, allowUnofficialFlag)
	}
	return false, fmt.Errorf("%s: ids starting with %q are reserved for the official packages, and this runtime's official list has no %s; "+
		"pass %s to take it anyway", id, officialPrefix, id, allowUnofficialFlag)
}

// isOfficialArchive reports whether sha256 is the digest of the archive the
// official list pins for id.
func isOfficialArchive(id, sha256 string) bool {
	listed, ok := officialSource(id)
	if !ok || sha256 == "" {
		return false
	}
	as, ok := parseArchiveSource(listed)
	return ok && as.SHA256 == sha256
}
