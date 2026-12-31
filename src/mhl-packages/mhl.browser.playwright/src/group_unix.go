//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// ownGroup makes cmd lead a process group: npx runs the server as a child.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
