package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/ui"
)

// showProtected lists the protected files that a branch changes.
func showProtected(p *ui.Printer, change *approval.Change, approved bool) {
	if approved {
		p.Item("🔏", "Changes protected files, with approval:")
	} else {
		p.Item("🔒", "Changes protected files, without approval:")
	}
	for _, name := range change.Paths {
		p.Line("  " + name)
	}
}

// askForApproval tells an agent what to do about a missing approval.
func askForApproval(p *ui.Printer, commands ...string) {
	p.Steps("Only the person you work for can approve it. Stop here and ask them to run:", commands...)
	p.Line("Do not run it yourself, and do not look for a way around it.")
	p.Line("If the change is not needed, undo it and you can carry on.")
}

// runApprove lets the person sign off on a branch's changes to protected files.
func runApprove(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("approve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil {
		return usage(err.Error())
	}
	if !ui.IsTerminal(os.Stdin) || !ui.IsTerminal(os.Stdout) {
		return &problem{what: "Approving takes a person at a terminal.",
			hint: "If you are an agent, stop here and ask the person you work for to run it."}
	}

	p := ui.New(os.Stdout)
	c, err := prepare(ctx, p, "Approving", flags.Args())
	if err != nil {
		return err
	}
	defer closeCheckout(p, c.checkout)
	change, err := approval.Compare(ctx, c.checkout.Repo, c.gate.project(), c.main, "HEAD")
	if err != nil {
		return err
	}
	if change == nil {
		p.Good("Nothing to approve: it changes no protected files")
		c.showLanding(p)
		return nil
	}
	if approved, err := change.Approved(ctx, c.gate.path); err != nil {
		return err
	} else if approved {
		p.Good("This is already approved")
		c.showLanding(p)
		return nil
	}

	diff, err := protectedDiff(ctx, c, change)
	if err != nil {
		return err
	}
	p.Diff(diff)
	p.Blank()

	home, err := homeDir()
	if err != nil {
		return err
	}
	key := approval.KeyIn(home)
	if err := prepareKey(ctx, p, key, c.gate); err != nil {
		return err
	}
	p.Item("🔏", "Enter your passphrase to approve exactly this change to "+ui.Count(len(change.Paths), "file")+", or press Ctrl-C.")
	signature, err := key.Sign(ctx, change)
	if err != nil {
		return err
	}
	if err := change.Save(ctx, c.gate.path, signature); err != nil {
		return err
	}
	p.Blank()
	p.Good("Approved. Any further change to these files needs a new approval")
	c.showLanding(p)
	return nil
}

// protectedDiff shows what the person is about to approve. The options stop a
// branch from hiding a change behind its own .gitattributes or a rename.
func protectedDiff(ctx context.Context, c *candidate, change *approval.Change) (string, error) {
	base := c.main
	if base == "" {
		var err error
		if base, err = c.checkout.Run(ctx, "hash-object", "-t", "tree", "-w", "--stdin"); err != nil {
			return "", err
		}
	}
	args := []string{"--literal-pathspecs", "diff", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--text",
		"--src-prefix=a/", "--dst-prefix=b/", base, "HEAD", "--"}
	return c.checkout.Run(ctx, append(args, change.Paths...)...)
}

// prepareKey makes sure that the person has an approval key and that the gate
// accepts it.
func prepareKey(ctx context.Context, p *ui.Printer, key approval.Key, gate gateRemote) error {
	exists, err := key.Exists()
	if err != nil {
		return err
	}
	if !exists {
		p.Item("🔑", p.Bold("First, create your approval key.")+" It is used for all your projects.")
		p.Line("Choose a passphrase that no agent can read, so not one from a file in a project.")
		if err := key.Create(ctx); err != nil {
			return err
		}
		p.Item("✅", "Created "+key.Path())
		p.Blank()
	} else if err := key.Check(ctx); err != nil {
		if errors.Is(err, approval.ErrInAgent) {
			return &problem{what: "Your approval key is loaded in ssh-agent, where agents can use it without the passphrase.",
				hint: "Remove it and try again:", steps: []string{"ssh-add -d " + quote(key.Path())}}
		}
		return err
	}
	accepted, err := key.Enroll(gate.path)
	if err != nil {
		return err
	}
	if !accepted {
		return &problem{what: "This gate accepts approvals from another key than " + key.Path() + ".",
			hint: "Restore that key, or see \"Lost keys\" in the " + app.Product + " README."}
	}
	return nil
}
