//go:build !windows

package runtime

import "os"

// renameLatest is os.Rename: on POSIX the rename onto the pointer is atomic,
// and a permission error is permanent, so there is nothing to retry.
func renameLatest(from, to string) error {
	return os.Rename(from, to)
}
