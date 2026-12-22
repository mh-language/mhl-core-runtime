//go:build linux || darwin

package usercache

import (
	"io/fs"
	"os"
	"syscall"
)

// ownersKnown: Go reads a file's owner here.
const ownersKnown = true

// ownedByUser reports whether this process's user owns the file.
func ownedByUser(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
