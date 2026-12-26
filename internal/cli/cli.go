// Package cli implements the commands.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/ui"
)

// problem is an expected failure, with what to do about it.
type problem struct {
	what  string
	hint  string
	steps []string
}

func (e *problem) Error() string { return e.what }

// errReported means the failure is already on the screen.
var errReported = errors.New("already reported")

// reportedError is a failure that is already on the screen, with a short
// reason for the record. It matches errReported.
type reportedError struct {
	reason string
	// complete means that what to do next has been explained too.
	complete bool
}

func (e *reportedError) Error() string        { return e.reason }
func (e *reportedError) Is(target error) bool { return target == errReported }

// Main runs one command and returns the exit code: 0 for success, 1 for a
// failure and 2 for a mistake in the command line.
func Main(args []string) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		command = "help"
	}
	var err error
	switch command {
	case "init":
		err = runInit(ctx, args)
	case "check":
		err = runCheck(ctx, args)
	case "approve":
		err = runApprove(ctx, args)
	case "mirror":
		err = runMirror(ctx, args)
	case "hook":
		err = runHook(ctx, args)
	case "version", "--version":
		fmt.Println(app.Command, app.Version)
	case "help", "--help", "-h":
		printHelp()
	default:
		err = usage(fmt.Sprintf("unknown command %q", command))
	}
	return report(ctx, err)
}

type usageError struct{ error }

func usage(msg string) error { return usageError{errors.New(msg)} }

func report(ctx context.Context, err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, errReported) {
		return 1
	}
	p := ui.New(os.Stderr)
	if ctx.Err() != nil {
		p.Bad("Interrupted")
		return 1
	}
	p.Bad(err.Error())
	var bad usageError
	if errors.As(err, &bad) {
		p.Steps("See the commands and options:", app.Command+" help")
		return 2
	}
	var known *problem
	if errors.As(err, &known) && known.hint != "" {
		p.Steps(known.hint, known.steps...)
	}
	return 1
}

func printHelp() {
	p := ui.New(os.Stdout)
	p.Item("🎓", p.Bold(app.Command)+p.Dim(" · nothing lands on "+app.Branch+" unless it passed its checks"))
	p.Blank()
	for _, c := range [][2]string{
		{"init", "Set up a gate for the project in this directory"},
		{"check [branch]", "Test a branch as the gate would, merged with the latest " + app.Branch},
		{"approve [branch]", "Sign off on a branch's changes to protected files (people only)"},
		{"mirror", "Copy accepted work to GitHub now, if it has fallen behind"},
		{"version", "Show the version"},
		{"help", "Show this help"},
	} {
		p.Line(p.Cyan(fmt.Sprintf("%-8s%-18s", app.Command, c[0])) + c[1])
	}
	p.Blank()
	p.Line(p.Bold("Options"))
	p.Line(p.Cyan(fmt.Sprintf("%-26s", "init --name <name>")) + "Name the gate something other than the directory")
	p.Line(p.Cyan(fmt.Sprintf("%-26s", "init --mirror <remote>")) + "Mirror to this remote or address, or to nothing with \"off\"")
	p.Line(p.Cyan(fmt.Sprintf("%-26s", "check --verbose")) + "Show the full output of every check")
	p.Blank()
	p.Line(p.Dim("Checks are listed in " + app.ChecksFile + ", one \"name: command\" per line."))
	p.Line(p.Dim("Everything in .proctor is protected. List more files in " + approval.ListFile + "."))
}
