//go:build !unix

package cron

// SpawnDetached is unsupported off Unix.
func SpawnDetached(exe string, args []string, logPath string) error { return ErrUnsupported }
