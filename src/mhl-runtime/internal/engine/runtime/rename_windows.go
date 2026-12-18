//go:build windows

package runtime

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// errorSharingViolation is ERROR_SHARING_VIOLATION, which package syscall
// does not name.
const errorSharingViolation = syscall.Errno(32)

// renameAttempts and renameBackoff bound the retries of a pointer rename
// that Windows refused for a moment: at most ~1 s in all.
const (
	renameAttempts = 20
	renameBackoff  = 5 * time.Millisecond
)

// renameLatest is os.Rename, tried again while Windows refuses it for a
// moment: ERROR_ACCESS_DENIED (the target being replaced by another rename)
// or ERROR_SHARING_VIOLATION (the target held open by another process, such
// as a scanner). Any other error, or the last attempt's, is returned as is.
func renameLatest(from, to string) error {
	var err error
	for attempt := 1; attempt <= renameAttempts; attempt++ {
		if err = os.Rename(from, to); err == nil || !transientRename(err) {
			return err
		}
		if attempt < renameAttempts {
			time.Sleep(time.Duration(attempt) * renameBackoff)
		}
	}
	return err
}

func transientRename(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.ERROR_ACCESS_DENIED || errno == errorSharingViolation
}
