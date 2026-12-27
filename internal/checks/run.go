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

	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/ui"
)

// exitNotFound is the shell's exit code for a command that is not installed.
const exitNotFound = 127

// Result is the outcome of one check.
type Result struct {
	Name    string
	Outcome string // Such as "passed in 1.2s".
}

// Failure describes the check that failed.
type Failure struct {
	Check
	ExitCode int
	Output   string
}

// CommandNotFound reports whether the check's program is not installed.
func (f *Failure) CommandNotFound() bool { return f.ExitCode == exitNotFound }

// Runner runs checks one after another in a checkout.
type Runner struct {
	Checkout *git.Checkout
	UI       *ui.Printer
	// Verbose shows the output of every check as it runs.
	Verbose bool
	// Base is the commit that main is at, or "" if there is no main yet.
	Base string
	// Head is the commit that would land. The checkout can be a merge of it.
	Head string
	// LogDir is where the output of each check is written.
	LogDir string
	// Results has the outcome of every check once Run returns.
	Results []Result
}

func (r *Runner) add(name, outcome string) {
	r.Results = append(r.Results, Result{name, outcome})
}

// env tells checks which commits they are looking at, so that a project can
// have rules about its commits.
func (r *Runner) env() []string {
	commits := r.Head
	if r.Base != "" {
		commits = r.Base + ".." + r.Head
	}
	return append(git.CleanEnv(), "CI=true", "PROCTOR=1",
		"PROCTOR_BASE="+r.Base, "PROCTOR_COMMITS="+commits)
}

// Run stops at the first failing check and returns it. The error is only for
// checks that could not be run at all.
func (r *Runner) Run(ctx context.Context, list []Check) (*Failure, error) {
	shell, err := git.Shell(ctx)
	if err != nil {
		return nil, err
	}
	width := 0
	for _, c := range list {
		width = max(width, len(c.Name))
	}
	for i, c := range list {
		failure, err := r.runOne(ctx, shell, c, width)
		if err != nil {
			return nil, fmt.Errorf("could not run check %q: %w", c.Name, err)
		}
		if failure != nil {
			for _, rest := range list[i+1:] {
				r.UI.Skipped(rest.Name, width)
				r.add(rest.Name, "not run")
			}
			return failure, nil
		}
	}
	return nil, nil
}

func (r *Runner) runOne(ctx context.Context, shell string, c Check, width int) (*Failure, error) {
	logPath := filepath.Join(r.LogDir, c.Name+".log")
	log, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer log.Close()

	cmd, alive, err := guarded(r.Checkout.Root(), shell, c.Command)
	if err != nil {
		return nil, err
	}
	defer context.AfterFunc(ctx, func() { alive.Close() })()
	cmd.Dir = r.Checkout.Dir
	cmd.Env = r.env()
	// Writing straight to a file means that a background process left behind
	// by the check cannot keep the gate waiting.
	var out io.Writer = log
	if r.Verbose {
		out = io.MultiWriter(log, r.UI.Writer())
		cmd.WaitDelay = 2 * time.Second
	}
	cmd.Stdout, cmd.Stderr = out, out

	start := time.Now()
	var stop func()
	if r.Verbose {
		r.UI.Command(c.Name, c.Command)
		stop = func() {}
	} else {
		stop = r.UI.Running(c.Name, width)
	}
	err = cmd.Run()
	stop()
	elapsed := time.Since(start)

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if cmd.ProcessState == nil {
		return nil, err
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // The command itself succeeded.
	}
	r.UI.Finished(c.Name, width, err == nil, elapsed)
	if err == nil {
		r.add(c.Name, "passed in "+ui.Duration(elapsed))
		return nil, nil
	}
	r.add(c.Name, fmt.Sprintf("failed in %s with exit code %d", ui.Duration(elapsed), cmd.ProcessState.ExitCode()))
	output, readErr := os.ReadFile(logPath)
	if readErr != nil {
		return nil, readErr
	}
	return &Failure{Check: c, ExitCode: cmd.ProcessState.ExitCode(), Output: string(output)}, nil
}
