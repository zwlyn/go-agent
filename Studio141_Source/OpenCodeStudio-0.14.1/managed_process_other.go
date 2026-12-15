//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func prepareManaged(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func attachManaged(cmd *exec.Cmd) (func(), error) {
	pid := cmd.Process.Pid
	return func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }, nil
}
