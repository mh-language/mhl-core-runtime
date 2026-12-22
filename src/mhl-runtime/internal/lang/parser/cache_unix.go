//go:build linux || darwin

package parser

import (
	"fmt"
	"io/fs"
	"syscall"
)

// fileIdentity is the device, inode and change time of a file: a binary put
// in another's place, or rewritten, has others.
func fileIdentity(info fs.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", uint64(st.Dev), st.Ino, ctimeOf(st))
}
