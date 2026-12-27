//go:build !windows

package checks

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// separate puts a command in a session of its own, so that whatever stops this
// process leaves the command alone. It also has no terminal there, on which it
// could wait for an answer.
func separate(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// group is a program with everything it starts.
type group struct{ id int }

func startGroup(cmd *exec.Cmd) (*group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &group{cmd.Process.Pid}, nil
}

// stop asks the programs to stop, and then makes them.
func (g *group) stop() {
	_ = syscall.Kill(-g.id, syscall.SIGTERM)
	for deadline := time.Now().Add(stopTime); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(-g.id, 0) != nil {
			return // Nothing is left.
		}
	}
	_ = syscall.Kill(-g.id, syscall.SIGKILL)
}

// release leaves alone what the check left running.
func (g *group) release() {}

// exitCode is the code that a shell would give.
func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
