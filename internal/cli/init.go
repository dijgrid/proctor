package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/checks"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

const remoteName = "gate"

var gateNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// cleanName turns a directory name into a gate name, such as "My demo (2)"
// into "My-demo-2".
func cleanName(s string) string {
	return strings.Trim(regexp.MustCompile(`[^A-Za-z0-9._]+`).ReplaceAllString(s, "-"), "-._")
}

// runInit sets up a gate. Running it again repairs or refreshes the setup.
func runInit(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "")
	mirrorTo := flags.String("mirror", "", "")
	if err := flags.Parse(args); err != nil {
		return usage(err.Error())
	}
	if flags.NArg() > 0 {
		return usage(fmt.Sprintf("init takes no argument %q", flags.Arg(0)))
	}

	repo, err := openProject(ctx)
	if err != nil {
		return err
	}
	source, err := repo.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	if *name == "" {
		// From a linked worktree, this is still the main project's directory.
		*name = filepath.Base(repo.Dir)
		if filepath.Base(source) == ".git" {
			*name = filepath.Base(filepath.Dir(filepath.FromSlash(source)))
		}
		*name = cleanName(*name)
	}
	if !gateNameRE.MatchString(*name) {
		return &problem{what: fmt.Sprintf("%q cannot be used as a gate name.", *name),
			hint: "Pick one with letters, digits, dots, - and _:", steps: []string{app.Command + " init --name my-project"}}
	}
	mainCommit, err := repo.Commit(ctx, branchRef)
	if err != nil {
		return err
	}
	if head, err := repo.Commit(ctx, "HEAD"); err != nil {
		return err
	} else if head != "" && mainCommit == "" {
		return &problem{what: "This project has commits but no local " + app.Branch + " branch, which is the one the gate protects.",
			hint: "Create it, or rename your main branch:", steps: []string{"git branch " + app.Branch, "git branch -m <old-name> " + app.Branch}}
	}

	home, err := homeDir()
	if err != nil {
		return err
	}
	gatePath := filepath.Join(home, "gates", *name+".git")
	gateURL := filepath.ToSlash(gatePath)
	oldURL, err := repo.Config(ctx, "--get", "remote."+remoteName+".url")
	if err != nil {
		return err
	}
	if oldURL != "" && oldURL != gateURL {
		return &problem{what: fmt.Sprintf("This project already has a remote called %q, at %s.", remoteName, oldURL),
			hint: "If that is an old gate, remove the remote and try again:", steps: []string{"git remote remove " + remoteName}}
	}

	created, err := createGate(ctx, gatePath, source)
	if err != nil {
		return err
	}
	gate := git.At(gatePath)

	p := ui.New(os.Stdout)
	p.Title("Setting up the gate", *name)
	p.Blank()
	if created {
		p.Item("✅", "Created the gate at "+gatePath)
	} else {
		p.Item("✅", "Refreshed the gate at "+gatePath)
	}

	// Someone with a key already should not have to wait for the first approval
	// before the gate knows it.
	key := approval.KeyIn(home)
	if exists, err := key.Exists(); err != nil {
		return err
	} else if exists {
		if _, err := key.Enroll(gatePath); err != nil {
			return err
		}
	}

	gateMain, err := gate.Commit(ctx, branchRef)
	if err != nil {
		return err
	}
	if gateMain == "" && mainCommit != "" {
		// Fetching does not run the hook, so existing history is taken as it is.
		if _, err := gate.Run(ctx, "fetch", "--quiet", filepath.ToSlash(repo.Dir), branchRef+":"+branchRef); err != nil {
			return err
		}
		p.Item("✅", fmt.Sprintf("Accepted the existing %s at %s as it is. Its history was not checked; every new commit will be", app.Branch, short(mainCommit)))
	}
	if oldURL == "" {
		if _, err := repo.Run(ctx, "remote", "add", remoteName, gateURL); err != nil {
			return err
		}
		p.Item("✅", fmt.Sprintf("Added the gate as the remote %q", remoteName))
	}
	if err := showResults(ctx, repo); err != nil {
		return err
	}
	if mainCommit != "" {
		if err := sendLFS(ctx, p, repo, mainCommit); err != nil {
			return err
		}
	}
	if err := setUpMirror(ctx, p, repo, gate, *mirrorTo); err != nil {
		return err
	}
	wrote, err := writeStarter(repo.Dir)
	if err != nil {
		return err
	}
	if wrote {
		p.Item("✅", "Wrote "+app.ChecksFile+" for you to fill in")
	}
	addedPlanFS, err := addPlanFS(repo.Dir)
	if err != nil {
		return err
	}
	if addedPlanFS {
		p.Item("✅", "Found .planfs, so "+app.ChecksFile+" now requires an open task on every commit")
		if !checks.PlanFSReady(ctx, repo.Dir) {
			p.Warn("That check needs PlanFS 1.6.0 or later. Until you have it, every push to " + app.Branch + " is refused")
			p.Line("  " + p.Cyan(checks.PlanFSInstall))
		}
	}
	guided, err := writeGuide(repo.Dir)
	if err != nil {
		return err
	}
	if len(guided) > 0 {
		p.Item("✅", "Told coding agents about the gate in "+strings.Join(guided, " and ")+". Commit that too")
	}
	warnOtherRemotes(ctx, p, repo, gateURL)

	p.Blank()
	if addedPlanFS && !wrote {
		p.Steps("Commit "+app.ChecksFile+", naming an open task, then approve and land it:", app.Command+" approve", "git push "+remoteName+" HEAD:"+app.Branch)
	} else if wrote {
		commit := "commit it"
		if addedPlanFS {
			commit = "commit it (naming an open task)"
		}
		p.Steps("Next, list your checks in "+app.ChecksFile+", "+commit+", then:",
			app.Command+" approve", "git push "+remoteName+" "+app.Branch)
	} else {
		p.Steps("Test your branch, then land it:", app.Command+" check", "git push "+remoteName+" HEAD:"+app.Branch)
	}
	return nil
}

// sendLFS gives the gate the content of the project's Git LFS files, which
// fetching main into it left behind.
func sendLFS(ctx context.Context, p *ui.Printer, repo git.Repo, commit string) error {
	uses, err := repo.UsesLFS(ctx, commit)
	if errors.Is(err, git.ErrNoLFS) {
		p.Warn("This project uses Git LFS, which is not installed. Until it is, every push to " + app.Branch + " is refused: https://git-lfs.com")
		return nil
	}
	if err != nil || !uses {
		return err
	}
	// Few clones have the content of every old commit, and the gate can do
	// without it.
	if _, err := repo.Run(ctx, "-c", "lfs.allowincompletepush=true", "lfs", "push", "--all", remoteName, branchRef); err != nil {
		return err
	}
	p.Item("✅", "Copied the project's Git LFS files to the gate")
	return nil
}

func homeDir() (string, error) {
	if dir := os.Getenv(app.HomeEnv); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "."+app.Product), nil
}

// createGate makes the bare repository and installs its hooks. It reports
// whether the gate is new.
func createGate(ctx context.Context, path, source string) (created bool, err error) {
	_, err = os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		created = true
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return false, err
		}
		if _, err := git.At("").Run(ctx, "init", "--quiet", "--bare", "--template=",
			"--initial-branch="+app.Branch, path); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	default:
		owner, err := git.At(path).Config(ctx, "--local", "--get", configSource)
		if err != nil {
			return false, err
		}
		if owner != source {
			what := fmt.Sprintf("There is already a gate called %q, for another project: %s", projectName(path), owner)
			if owner == "" {
				what = path + " exists but its setup never finished, or it is not a gate."
			}
			return false, &problem{what: what,
				hint: "Give this one its own name:", steps: []string{app.Command + " init --name another-name"}}
		}
	}

	gate := git.At(path)
	hooks := filepath.Join(path, "hooks")
	for _, kv := range [][2]string{
		{configSource, source},
		{configGate, "true"},
		// Without this, a hooks path in the person's own git config would
		// switch the gate off.
		{"core.hooksPath", filepath.ToSlash(hooks)},
	} {
		if _, err := gate.Run(ctx, "config", "--local", kv[0], kv[1]); err != nil {
			return false, err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		return false, err
	}
	// Any failure to start the command makes the first hook fail, so the push
	// is refused and not let through unchecked.
	for name := range gateHooks {
		script := fmt.Sprintf(`#!/bin/sh
# Installed by %[1]s. Run "%[2]s init" in the project to refresh it.
proctor=%[3]s
if [ ! -x "$proctor" ]; then
	echo "❌ The gate cannot find $proctor, so it cannot check this push."
	echo "💡 Install %[2]s again, then run \"%[2]s init\" in the project."
	exit 1
fi
exec "$proctor" hook %[4]s
`, app.Product, app.Command, "'"+strings.ReplaceAll(filepath.ToSlash(exe), "'", `'\''`)+"'", name)
		file := filepath.Join(hooks, name)
		if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
			return false, err
		}
		if err := os.Chmod(file, 0o755); err != nil {
			return false, err
		}
	}
	return created, nil
}

// showResults makes git fetch the results from the gate and show them in
// git log.
func showResults(ctx context.Context, repo git.Repo) error {
	for _, kv := range [][2]string{
		{"remote." + remoteName + ".fetch", "+" + record.NotesPattern + ":" + record.NotesPattern},
		{"notes.displayRef", record.NotesPattern},
	} {
		have, err := repo.Config(ctx, "--local", "--get-all", kv[0])
		if err != nil {
			return err
		}
		if slices.Contains(strings.Split(have, "\n"), kv[1]) {
			continue
		}
		if _, err := repo.Run(ctx, "config", "--local", "--add", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

func writeStarter(dir string) (bool, error) {
	path := filepath.Join(dir, filepath.FromSlash(app.ChecksFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(checks.Starter)
	return true, errors.Join(err, f.Close())
}

// addPlanFS adds a check of the pushed commits to a project that plans with
// PlanFS. Any mention of PlanFS in the file, even in a comment, means that the
// person has already dealt with it.
func addPlanFS(dir string) (bool, error) {
	if info, err := os.Stat(filepath.Join(dir, ".planfs")); err != nil || !info.IsDir() {
		return false, nil
	}
	path := filepath.Join(dir, filepath.FromSlash(app.ChecksFile))
	text, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if strings.Contains(strings.ToLower(string(text)), "planfs") {
		return false, nil
	}
	if len(text) > 0 && !strings.HasSuffix(string(text), "\n") {
		text = append(text, '\n')
	}
	text = append(text, checks.PlanFS...)
	return true, os.WriteFile(path, text, 0o644)
}

// warnOtherRemotes points out ways around the gate that setup leaves alone.
func warnOtherRemotes(ctx context.Context, p *ui.Printer, repo git.Repo, gateURL string) {
	names, err := repo.Run(ctx, "remote")
	if err != nil {
		return
	}
	for _, name := range strings.Fields(names) {
		if name == remoteName {
			continue
		}
		if url, err := repo.Config(ctx, "--get", "remote."+name+".pushurl"); err == nil && url == gateURL {
			continue
		}
		p.Warn(fmt.Sprintf("The remote %q is unchanged, so pushes to it still skip the gate. To send them to the gate:", name))
		p.Line("  " + p.Cyan("git remote set-url --push "+quote(name)+" "+quote(gateURL)))
	}
}
