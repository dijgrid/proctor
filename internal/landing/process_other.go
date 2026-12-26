//go:build !windows

package landing

import (
	"os/exec"
	"syscall"
)

// Detach puts a command in a session of its own, so that whatever stops the
// one who started it leaves it alone.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func stopTree(pid int) error { return syscall.Kill(-pid, syscall.SIGTERM) }
