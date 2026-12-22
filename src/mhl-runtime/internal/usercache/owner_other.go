//go:build !linux && !darwin

package usercache

import "io/fs"

// ownersKnown: Go cannot read a file's owner here as on Linux and macOS
// (Windows), so no record is trusted, or written.
const ownersKnown = false

func ownedByUser(fs.FileInfo) bool { return false }
