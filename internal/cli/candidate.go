package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

// candidate is a branch as it would land on main now.
type candidate struct {
	repo     git.Repo
	gate     gateRemote
	label    string // A name for the branch that git push accepts.
	commit   string
	main     string // The gate's main, or "" if there is none yet.
	behind   bool   // main has commits that the branch lacks.
	checkout *git.Checkout
}

// prepare makes a clean checkout of a branch merged with the gate's main. The
// caller closes the checkout with closeCheckout.
func prepare(ctx context.Context, p *ui.Printer, action string, args []string) (*candidate, error) {
	if len(args) > 1 {
		return nil, usage("name one branch at a time")
	}
	c := &candidate{}
	var err error
	if c.repo, err = openProject(ctx); err != nil {
		return nil, err
	}
	if c.gate, err = findGate(ctx, c.repo); err != nil {
		return nil, err
	}
	if _, err := c.repo.Run(ctx, "fetch", "--quiet", "--no-tags", c.gate.remote,
		"+refs/heads/*:refs/remotes/"+c.gate.remote+"/*", "+"+record.NotesPattern+":"+record.NotesPattern); err != nil {
		return nil, fmt.Errorf("cannot read the gate: %w", err)
	}
	if c.main, err = c.repo.Commit(ctx, "refs/remotes/"+c.gate.remote+"/"+app.Branch); err != nil {
		return nil, err
	}
	if c.label, c.commit, err = resolveBranch(ctx, c.repo, c.gate, args); err != nil {
		return nil, err
	}

	p.Title(action+" "+c.label, c.gate.project())
	p.Line(describe(ctx, c.repo, c.commit))
	if len(args) == 0 {
		if status, err := c.repo.Run(ctx, "status", "--porcelain"); err == nil && status != "" {
			p.Warn(ui.Count(len(strings.Split(status, "\n")), "uncommitted file") + " left out: only commits count")
		}
	}

	objects, err := c.repo.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	// The gate has the content of Git LFS files that were pushed from elsewhere.
	stores := []string{objects, filepath.Join(c.gate.path, "objects")}
	if c.checkout, err = git.NewCheckout(ctx, c.gate.project(), c.commit, stores); err != nil {
		return nil, explainLFS(err, "Get it, then try again:", "git lfs fetch --all")
	}
	if err := c.merge(ctx, p); err != nil {
		closeCheckout(p, c.checkout)
		return nil, err
	}
	p.Blank()
	return c, nil
}

// explainLFS says what to do if a checkout failed because of Git LFS.
func explainLFS(err error, hint string, steps ...string) error {
	var missing *git.MissingLFSFile
	switch {
	case errors.Is(err, git.ErrNoLFS):
		return &problem{what: "This project uses Git LFS, which is not installed on this computer.",
			hint: "Install it, then try again: https://git-lfs.com"}
	case errors.As(err, &missing):
		return &problem{what: "The content of the Git LFS file " + missing.Name + " is missing.", hint: hint, steps: steps}
	}
	return err
}

// closeCheckout deletes a checkout, and says so if that fails. It does not
// change the outcome, which is already decided.
func closeCheckout(p *ui.Printer, checkout *git.Checkout) {
	if checkout.Close() != nil {
		p.Warn("Could not delete the temporary checkout. A check may have left a program running in it:")
		p.Line("  " + checkout.Root())
	}
}

func (c *candidate) merge(ctx context.Context, p *ui.Printer) error {
	if c.main == "" {
		return nil
	}
	upToDate, err := c.repo.Test(ctx, "merge-base", "--is-ancestor", c.main, c.commit)
	if err != nil || upToDate {
		return err
	}
	c.behind = true
	err = c.checkout.Merge(ctx, c.main)
	var conflict *git.MergeConflict
	if errors.As(err, &conflict) {
		p.Blank()
		p.Bad(fmt.Sprintf("%s conflicts with %s", c.label, app.Branch))
		for _, f := range conflict.Files {
			p.Line("• " + f)
		}
		p.Steps("On that branch, merge "+app.Branch+" and resolve the conflicts:", c.mergeSteps()...)
		return errReported
	}
	if err != nil {
		return err
	}
	p.Line(p.Dim("merged with " + app.Branch + " at " + short(c.main)))
	return nil
}

func (c *candidate) mergeSteps() []string {
	return []string{
		"git fetch " + quote(c.gate.remote),
		"git merge " + quote(c.gate.remote+"/"+app.Branch),
	}
}

// showLanding explains how to land the branch.
func (c *candidate) showLanding(p *ui.Printer) {
	target := c.label + ":" + app.Branch
	if c.label == app.Branch {
		target = c.label
	}
	push := "git push " + quote(c.gate.remote) + " " + quote(target)
	if c.behind {
		p.Steps(app.Branch+" has moved on, so merge it before you push:", append(c.mergeSteps(), push)...)
	} else if c.commit != c.main {
		p.Steps("To land it:", push)
	}
}

// resolveBranch turns the argument into a name that git push accepts and a
// commit. A local branch wins over one that is only stored in the gate.
func resolveBranch(ctx context.Context, repo git.Repo, gate gateRemote, args []string) (label, commit string, err error) {
	if len(args) == 0 {
		commit, err = repo.Commit(ctx, "HEAD")
		if err == nil && commit == "" {
			err = &problem{what: "There is nothing to check, because this branch has no commits yet."}
		}
		label = "HEAD"
		if name, symErr := repo.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); symErr == nil {
			label = name
		}
		return label, commit, err
	}
	for _, c := range []struct{ ref, label string }{
		{"refs/heads/" + args[0], args[0]},
		{"refs/remotes/" + gate.remote + "/" + args[0], gate.remote + "/" + args[0]},
		{args[0], args[0]},
	} {
		commit, err := repo.Commit(ctx, c.ref)
		if err != nil || commit != "" {
			return c.label, commit, err
		}
	}
	return "", "", &problem{what: fmt.Sprintf("There is no branch or commit called %q here or in the gate.", args[0]),
		hint: "See the branches:", steps: []string{"git branch --all"}}
}
