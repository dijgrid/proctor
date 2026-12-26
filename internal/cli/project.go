package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
)

const (
	branchRef = "refs/heads/" + app.Branch

	configGate   = app.Product + ".gate"   // "true" marks a repository as a gate.
	configSource = app.Product + ".source" // The repository the gate was made for.
)

// openProject finds the working copy around the current directory.
func openProject(ctx context.Context) (git.Repo, error) {
	top, err := git.At("").Run(ctx, "rev-parse", "--show-toplevel")
	if git.ExitCode(err) > 0 {
		return git.Repo{}, &problem{what: "This directory is not inside a git working copy.",
			hint: "Go to your project, or start one:", steps: []string{"git init --initial-branch=" + app.Branch}}
	}
	if err != nil {
		return git.Repo{}, err
	}
	return git.At(filepath.FromSlash(top)), nil
}

// gateRemote is the remote of a working copy that points at its gate.
type gateRemote struct {
	remote string
	path   string
}

func (g gateRemote) project() string { return projectName(g.path) }

func projectName(gatePath string) string {
	return strings.TrimSuffix(filepath.Base(gatePath), ".git")
}

// findGate looks for the remote that is a gate, whatever it is called: setup
// names it "gate", but a clone of the gate calls it "origin".
func findGate(ctx context.Context, repo git.Repo) (gateRemote, error) {
	names, err := repo.Run(ctx, "remote")
	if err != nil {
		return gateRemote{}, err
	}
	for _, name := range strings.Fields(names) {
		url, err := repo.Config(ctx, "--get", "remote."+name+".url")
		if err != nil {
			continue
		}
		path := filepath.FromSlash(strings.TrimPrefix(url, "file://"))
		if !filepath.IsAbs(path) {
			path = filepath.Join(repo.Dir, path)
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			continue
		}
		if isGate, _ := git.At(path).Config(ctx, "--local", "--get", configGate); isGate == "true" {
			return gateRemote{remote: name, path: path}, nil
		}
	}
	return gateRemote{}, &problem{what: "This project has no gate yet.",
		hint: "Set one up:", steps: []string{app.Command + " init"}}
}

func short(commit string) string { return commit[:min(9, len(commit))] }

// describe formats a commit as its short ID and subject.
func describe(ctx context.Context, repo git.Repo, commit string) string {
	subject, err := repo.Run(ctx, "log", "-1", "--format=%s", commit)
	if err != nil {
		return short(commit)
	}
	if r := []rune(subject); len(r) > 60 {
		subject = string(r[:59]) + "…"
	}
	return short(commit) + "  " + subject
}

// quote makes s safe to paste into a POSIX shell.
func quote(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@+", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
