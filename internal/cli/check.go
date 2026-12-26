package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

// runCheck tests a branch the way the gate would if it were merged now.
func runCheck(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	verbose := flags.Bool("verbose", false, "")
	// The flag package stops at the first argument, but "check branch --verbose"
	// is just as natural as the reverse.
	var branches []string
	for rest := args; ; {
		if err := flags.Parse(rest); err != nil {
			return usage(err.Error())
		}
		if flags.NArg() == 0 {
			break
		}
		branches = append(branches, flags.Arg(0))
		rest = flags.Args()[1:]
	}

	p := ui.New(os.Stdout)
	c, err := prepare(ctx, p, "Checking", branches)
	if err != nil {
		return err
	}
	defer closeCheckout(p, c.checkout)
	change, err := approval.Compare(ctx, c.checkout.Repo, c.gate.project(), c.main, "HEAD")
	if err != nil {
		return err
	}

	// The logs outlive the checkout, so that reading more of a failure does not
	// take another run.
	run, err := record.StartCheck(c.gate.path, c.commit)
	if err != nil {
		return fmt.Errorf("cannot keep the output of the checks: %w", err)
	}
	start := time.Now()
	results, err := exam{c.checkout, c.main, c.commit, run.Dir, *verbose}.run(ctx, p)
	if err != nil {
		if errors.Is(err, errReported) && len(results) > 0 {
			p.Line(p.Dim("Full output: " + run.Dir))
			p.Item("💡", "Fix it, commit the fix, and check again.")
		} else {
			run.Discard()
		}
		return err
	}
	run.Discard()
	p.Blank()
	p.Good(fmt.Sprintf("%s passed in %s", ui.Count(len(results), "check"), ui.Duration(time.Since(start))))
	if change != nil {
		approved, err := change.Approved(ctx, c.gate.path)
		if err != nil {
			return err
		}
		showProtected(p, change, approved)
		if !approved {
			p.Bad("Not ready to land: the gate would refuse this until it is approved")
			askForApproval(p, "cd "+quote(c.repo.Dir), app.Command+" approve "+quote(c.label))
			return errReported
		}
	}
	c.showLanding(p)
	return nil
}
