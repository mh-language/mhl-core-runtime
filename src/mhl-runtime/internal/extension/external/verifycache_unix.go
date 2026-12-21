//go:build linux || darwin

package external

import (
	"errors"
	"os"
	"syscall"
)

// stampOf stamps one file, with the change time and inode its stat carries.
func stampOf(path string, info os.FileInfo) (fileStamp, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileStamp{}, errors.New("no stat for " + path)
	}
	return fileStamp{
		Path:  path,
		Size:  info.Size(),
		Mode:  uint32(info.Mode()),
		MTime: info.ModTime().UnixNano(),
		CTime: ctimeOf(st),
		Dev:   uint64(st.Dev), // int32 on darwin, uint64 on linux
		Ino:   st.Ino,
	}, nil
}

// ownedByUser reports whether this process's user owns the file.
func ownedByUser(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
