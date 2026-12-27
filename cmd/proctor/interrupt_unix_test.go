//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestKilledPushLeavesNothing(t *testing.T) {
	// Tools that run commands kill everything in the command's process group.
	push := func(*project) *exec.Cmd {
		cmd := exec.Command("git", "push", "gate", "main")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd
	}
	interrupted(t, busy, push, func(_ *project, p *os.Process) error { return syscall.Kill(-p.Pid, syscall.SIGKILL) })
}
