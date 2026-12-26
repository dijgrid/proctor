package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/checks"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/ui"
)

// exam is a checkout to test, and what it is tested as.
type exam struct {
	checkout *git.Checkout
	base     string // The current main, or "" if there is none.
	head     string // The commit that would land on it.
	logDir   string // Where the output of the checks goes.
	verbose  bool
}

// run applies the project's rules and explains any failure. The gate and the
// check command share it, so that one predicts the other. The results are also
// returned if a check failed.
func (e exam) run(ctx context.Context, p *ui.Printer) ([]checks.Result, error) {
	// Read from git and not from disk, where the file could be a symlink.
	text, err := e.checkout.Run(ctx, "cat-file", "blob", "HEAD:"+app.ChecksFile)
	if git.ExitCode(err) > 0 {
		reason := "There is no " + app.ChecksFile + " in this commit"
		p.Bad(reason)
		p.Steps("Create it with one \"name: command\" per line and commit it, for example:", "test: npm test")
		return nil, &reportedError{reason: reason}
	}
	if err != nil {
		return nil, err
	}
	list, err := checks.Parse(text)
	if err != nil {
		p.Bad(err.Error())
		if errors.Is(err, checks.ErrNone) {
			p.Steps("Add at least one and commit it, for example:", "test: npm test")
		}
		return nil, &reportedError{reason: err.Error()}
	}

	runner := &checks.Runner{Checkout: e.checkout, UI: p, Base: e.base, Head: e.head, LogDir: e.logDir, Verbose: e.verbose}
	failure, err := runner.Run(ctx, list)
	if err != nil {
		return runner.Results, err
	}
	if failure != nil {
		reason := fmt.Sprintf("%s failed with exit code %d", failure.Name, failure.ExitCode)
		p.Blank()
		p.Bad(reason)
		p.Line(p.Cyan("$ " + failure.Command))
		if !e.verbose {
			p.Output(failure.Output)
		}
		if failure.NeedsPlanFS() {
			p.Steps("Your commits are not the problem. This check needs PlanFS 1.6.0 or later:", checks.PlanFSInstall)
		} else if failure.CommandNotFound() {
			p.Item("💡", "A command was not found. Install it, or fix its name in "+app.ChecksFile+".")
		}
		return runner.Results, &reportedError{reason: reason}
	}
	return runner.Results, nil
}
