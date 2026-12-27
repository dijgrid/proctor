package checks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
)

// GuardCommand is the hidden command that runs a check as Guard.
const GuardCommand = "guard"

// stopTime is how long an interrupted check has to stop by itself.
const stopTime = 10 * time.Second

// guarded returns a command that runs a check through Guard. Closing the
// returned pipe stops the check, and so does the end of this process.
func guarded(root, shell, command string) (*exec.Cmd, io.Closer, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	// -e makes "a; b" fail when a fails, so a command cannot hide a failure
	// by accident.
	cmd := exec.Command(self, GuardCommand, root, shell, "-e", "-c", command)
	separate(cmd)
	alive, err := cmd.StdinPipe()
	return cmd, alive, err
}

// Guard runs a check for another Proctor process and returns the check's exit
// code. It is a process of its own so that it can still clean up if the other
// one is killed. Once that one closes the pipe or is gone, Guard stops
// everything the check has started and deletes the checkout.
func Guard(ctx context.Context, args []string) (int, error) {
	if len(args) < 2 {
		return 0, errors.New("the " + GuardCommand + " command is only for " + app.Command + " itself")
	}
	root := args[0]
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	programs, err := startGroup(cmd)
	if err != nil {
		return 0, fmt.Errorf("cannot start the check: %w", err)
	}
	// Windows cannot delete the directory that a process is in.
	_ = os.Chdir(filepath.Dir(root))
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	abandoned := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(abandoned)
	}()

	select {
	case <-ended:
		programs.release()
		return exitCode(cmd.ProcessState), nil
	case <-abandoned:
	case <-ctx.Done():
	}
	programs.stop()
	_ = git.RemoveCheckout(root)
	return 1, nil
}
