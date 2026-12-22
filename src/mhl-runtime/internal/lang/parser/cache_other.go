//go:build !linux && !darwin

package parser

import "io/fs"

// fileIdentity has nothing to add where the platform gives no inode Go can
// read; no record is read there anyway (usercache.Trusted).
func fileIdentity(fs.FileInfo) string { return "" }
