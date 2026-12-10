//go:build unix

package cron

import (
	"os"
	"os/exec"
	"syscall"
)

// SpawnDetached starts exe with args in a session of its own and does not
// wait for it: the dispatcher returns at once, so a long job never holds up
// the next tick (launchd starts no new tick while one runs; cron waits on
// an inherited stdout to mail it). stdin is /dev/null and stdout/stderr are
// appended to logPath, never inherited.
func SpawnDetached(exe string, args []string, logPath string) error {
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
