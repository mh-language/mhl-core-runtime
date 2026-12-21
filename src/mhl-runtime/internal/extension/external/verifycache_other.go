//go:build !linux && !darwin

package external

import (
	"errors"
	"os"
)

// stampOf fails where the platform gives no change time and inode Go can
// read (Windows): there, every run hashes its packages.
func stampOf(path string, _ os.FileInfo) (fileStamp, error) {
	return fileStamp{}, errors.New("no change time to stamp " + path + " with on this platform")
}

func ownedByUser(os.FileInfo) bool { return false }
