package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/mirror"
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
	c, err := locate(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := c.open(ctx, p, action); err != nil {
		return nil, err
	}
	if len(args) == 0 {
		if status, err := c.repo.Run(ctx, "status", "--porcelain"); err == nil && status != "" {
			p.Warn(ui.Count(len(strings.Split(status, "\n")), "uncommitted file") + " left out: only commits count")
		}
	}
	p.Blank()
	return c, nil
}

// locate finds the branch to work on and the latest main.
func locate(ctx context.Context, args []string) (*candidate, error) {
	if len(args) > 1 {
		return nil, usage("name one branch at a time")
	}
	c, err := connect(ctx)
	if err != nil {
		return nil, err
	}
	c.label, c.commit, err = resolveBranch(ctx, c.repo, c.gate, args)
	return c, err
}

// connect finds the project's gate and gets the latest from it.
func connect(ctx context.Context) (*candidate, error) {
	c := &candidate{}
	var err error
	if c.repo, err = openProject(ctx); err != nil {
		return nil, err
	}
	if c.gate, err = findGate(ctx, c.repo); err != nil {
		return nil, err
	}
	if err := c.fetch(ctx); err != nil {
		return nil, err
	}
	c.main, err = c.gateMain(ctx)
	return c, err
}

func (c *candidate) fetch(ctx context.Context) error {
	if _, err := c.repo.Run(ctx, "fetch", "--quiet", "--no-tags", c.gate.remote,
		"+refs/heads/*:refs/remotes/"+c.gate.remote+"/*", "+"+record.NotesPattern+":"+record.NotesPattern); err != nil {
		return fmt.Errorf("cannot read the gate: %w", err)
	}
	return nil
}

func (c *candidate) gateMain(ctx context.Context) (string, error) {
	return c.repo.Commit(ctx, "refs/remotes/"+c.gate.remote+"/"+app.Branch)
}

// landed reports whether the branch is on main already.
func (c *candidate) landed(ctx context.Context) (bool, error) {
	if c.main == "" {
		return false, nil
	}
	return c.repo.Test(ctx, "merge-base", "--is-ancestor", c.commit, c.main)
}

// open makes a clean checkout of the branch as it would be on main.
func (c *candidate) open(ctx context.Context, p *ui.Printer, action string) error {
	p.Title(action+" "+spoken(c.label), c.gate.project())
	p.Line(describe(ctx, c.repo, c.commit))

	start := c.commit
	if c.main != "" {
		upToDate, err := c.repo.Test(ctx, "merge-base", "--is-ancestor", c.main, c.commit)
		if err != nil {
			return err
		}
		if !upToDate {
			// The branch is merged into main and not the reverse, so that the
			// first parents of main are what was on it before.
			c.behind, start = true, c.main
		}
	}
	objects, err := c.repo.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return err
	}
	// The gate has the content of Git LFS files that were pushed from elsewhere.
	stores := []string{objects, filepath.Join(c.gate.path, "objects")}
	if c.checkout, err = git.NewCheckout(ctx, c.gate.project(), start, stores); err != nil {
		return explainLFS(err, "Get it, then try again:", "git lfs fetch --all")
	}
	if c.behind {
		if err := c.merge(ctx, p); err != nil {
			closeCheckout(p, c.checkout)
			return err
		}
	}
	return nil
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
	// The merge can end up on main, so it is made in the person's name.
	for _, key := range []string{"user.name", "user.email"} {
		value, err := c.repo.Config(ctx, "--get", key)
		if err != nil {
			return err
		}
		if value == "" {
			value = app.Product
		}
		if _, err := c.checkout.Run(ctx, "config", key, value); err != nil {
			return err
		}
	}
	message := "Merge branch '" + c.label + "'"
	if isPullRequest(c.label) {
		message = "Merge pull request #" + c.label
	}
	err := c.checkout.Merge(ctx, c.commit, message)
	var conflict *git.MergeConflict
	if errors.As(err, &conflict) {
		p.Blank()
		p.Bad(fmt.Sprintf("%s conflicts with %s", spoken(c.label), app.Branch))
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

// sendLFS gives the gate the content of the branch's Git LFS files. The gate
// says so if any is still missing.
func (c *candidate) sendLFS(ctx context.Context) error {
	if uses, err := c.repo.UsesLFS(ctx, c.commit); err != nil || !uses {
		return err
	}
	old := c.main
	if old == "" {
		old = git.ZeroOID
	}
	repo := c.repo
	repo.Input = fmt.Sprintf("HEAD %s %s %s\n", c.commit, branchRef, old)
	url, err := repo.Config(ctx, "--get", "remote."+c.gate.remote+".url")
	if err != nil {
		return err
	}
	_, err = repo.Run(ctx, "-c", "lfs.allowincompletepush=true", "lfs", "pre-push", c.gate.remote, url)
	return err
}

func (c *candidate) mergeSteps() []string {
	return []string{
		"git fetch " + quote(c.gate.remote),
		"git merge " + quote(c.gate.remote+"/"+app.Branch),
	}
}

// showLanding explains how to land the branch.
func (c *candidate) showLanding(p *ui.Printer) {
	if c.commit != c.main {
		p.Steps("To land it:", app.Command+" land "+quote(c.label))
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
	if isPullRequest(args[0]) {
		return fetchPullRequest(ctx, repo, gate, strings.TrimPrefix(args[0], "#"))
	}
	return "", "", &problem{what: fmt.Sprintf("There is no branch or commit called %q here or in the gate.", args[0]),
		hint: "See the branches:", steps: []string{"git branch --all"}}
}

var pullRequestRE = regexp.MustCompile(`^#?[1-9][0-9]{0,8}$`)

func isPullRequest(name string) bool { return pullRequestRE.MatchString(name) }

// spoken is how to refer to a branch in a sentence.
func spoken(label string) string {
	if isPullRequest(label) {
		return "pull request " + label
	}
	return label
}

// fetchPullRequest gets a pull request's latest commit from the mirror. Git can
// do that without GitHub's own tools, but it cannot tell which branch the pull
// request is for or whether it is still open.
func fetchPullRequest(ctx context.Context, repo git.Repo, gate gateRemote, number string) (label, commit string, err error) {
	url, err := mirror.Setting(ctx, git.At(gate.path))
	if err != nil {
		return "", "", err
	}
	if url == "" || url == mirror.Off {
		return "", "", &problem{what: "There is no branch called " + number + ", and no mirror on GitHub to get a pull request from."}
	}
	ref := "refs/" + app.Product + "/pull/" + number
	if _, err := repo.Run(ctx, "fetch", "--quiet", "--no-tags", url, "+refs/pull/"+number+"/head:"+ref); err != nil {
		var gitErr *git.Error
		if errors.As(err, &gitErr) && strings.Contains(gitErr.Stderr, "refs/pull/") {
			return "", "", &problem{what: "There is no branch or pull request " + number + "."}
		}
		return "", "", fmt.Errorf("cannot get pull request %s: %w", number, err)
	}
	if commit, err = repo.Commit(ctx, ref); err != nil {
		return "", "", err
	}
	if uses, err := repo.UsesLFS(ctx, commit); err == nil && uses {
		address, err := repo.Run(ctx, "ls-remote", "--get-url", url)
		if err != nil {
			return "", "", err
		}
		if _, err := repo.Run(ctx, "lfs", "fetch", git.LFSAddress(address), ref); err != nil {
			return "", "", fmt.Errorf("cannot get the Git LFS files of pull request %s: %w", number, err)
		}
	}
	return number, commit, nil
}
