package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/mirror"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

func mirrorOf(ctx context.Context, gate git.Repo) (*mirror.Mirror, error) {
	source, err := gate.Config(ctx, "--local", "--get", configSource)
	if err != nil {
		return nil, err
	}
	return mirror.Of(ctx, gate, filepath.FromSlash(source))
}

// updateMirror sends what the mirror lacks, after a push to the gate.
func updateMirror(ctx context.Context, p *ui.Printer, gate git.Repo) {
	m, err := mirrorOf(ctx, gate)
	if err != nil || m == nil {
		return
	}
	if pending, err := m.Pending(ctx); err != nil || pending == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, mirror.Timeout)
	defer cancel()
	if err := m.Push(ctx); err != nil {
		p.Warn("The gate accepted " + app.Branch + ", but could not copy it to " + m.String() + ": " + err.Error())
		if errors.Is(err, mirror.ErrDiverged) {
			showDiverged(p, m)
		} else {
			p.Line("Nothing is lost. The next push to the gate tries again, and so does: " + p.Cyan(app.Command+" mirror"))
		}
		return
	}
	p.Item("🌐", "Copied "+app.Branch+" to "+m.String())
}

// showDiverged explains how to get commits from the mirror into the gate.
func showDiverged(p *ui.Printer, m *mirror.Mirror) {
	p.Line("Nothing there was overwritten. Merge that " + app.Branch + " into yours and push it to the gate, and the copy can continue.")
}

// runMirror brings the mirror up to date without a push to the gate.
func runMirror(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usage("mirror takes no arguments")
	}
	repo, err := openProject(ctx)
	if err != nil {
		return err
	}
	found, err := findGate(ctx, repo)
	if err != nil {
		return err
	}
	m, err := mirrorOf(ctx, git.At(found.path))
	if err != nil {
		return err
	}
	if m == nil {
		return &problem{what: "This project has no mirror.",
			hint: "Choose one, by the name of a remote or its address:", steps: []string{app.Command + " init --mirror origin"}}
	}
	p := ui.New(os.Stdout)
	p.Title("Mirroring to "+m.String(), found.project())
	if err := m.Push(ctx); err != nil {
		p.Bad("Could not copy " + app.Branch + ": " + err.Error())
		if errors.Is(err, mirror.ErrDiverged) {
			showDiverged(p, m)
		}
		return errReported
	}
	p.Good("Up to date")
	return nil
}

// setUpMirror decides where accepted work is copied to. choice is what the
// person asked for, or "" to keep the current setting or find a GitHub remote.
func setUpMirror(ctx context.Context, p *ui.Printer, repo, gate git.Repo, choice string) error {
	url := choice
	if choice == "" {
		current, err := mirror.Setting(ctx, gate)
		if err != nil {
			return err
		}
		if url = current; url == "" {
			if url, err = githubRemote(ctx, repo); err != nil {
				return err
			}
		}
	} else if choice != mirror.Off {
		if address, err := repo.Config(ctx, "--get", "remote."+choice+".url"); err == nil && address != "" {
			url = address
		} else if !strings.ContainsAny(choice, `/\:`) {
			return &problem{what: "There is no remote called \"" + choice + "\" to mirror to.",
				hint: "See the remotes:", steps: []string{"git remote -v"}}
		}
	}
	if url == "" {
		return nil
	}
	if err := mirror.Set(ctx, gate, url); err != nil {
		return err
	}
	if url == mirror.Off {
		p.Item("🌐", "Accepted work stays on this computer. Nothing is copied to GitHub")
		return nil
	}
	m, err := mirrorOf(ctx, gate)
	if err != nil || m == nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, mirror.Timeout)
	defer cancel()
	if err := m.Test(ctx); err != nil {
		p.Warn("Accepted work should be copied to " + m.String() + ", but that does not work yet: " + err.Error())
		if errors.Is(err, mirror.ErrDiverged) {
			showDiverged(p, m)
		} else {
			p.Line("It uses this project's own git sign-in. Once that can push there, run: " + p.Cyan(app.Command+" mirror"))
		}
		return nil
	}
	if notes, err := gate.Run(ctx, "for-each-ref", record.NotesRef); err == nil && notes == "" {
		if err := m.Adopt(ctx); err != nil {
			p.Warn("Could not look for earlier results in " + m.String() + ": " + err.Error())
		}
	}
	p.Item("🌐", "Accepted work will be copied to "+m.String()+", with this project's own git sign-in")
	if _, err := os.Stat(filepath.Join(repo.Dir, ".github", "workflows")); err == nil {
		p.Warn("This project has GitHub Actions workflows. The copy can still set them off, and use up minutes")
	}
	return nil
}

// githubRemote returns the address of the project's GitHub remote. If there
// are several, only one called origin is an obvious choice.
func githubRemote(ctx context.Context, repo git.Repo) (string, error) {
	names, err := repo.Run(ctx, "remote")
	if err != nil {
		return "", err
	}
	var found []string
	for _, name := range strings.Fields(names) {
		url, err := repo.Config(ctx, "--get", "remote."+name+".url")
		if err != nil {
			return "", err
		}
		if !mirror.IsGitHub(url) {
			continue
		}
		if name == "origin" {
			return url, nil
		}
		found = append(found, url)
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return "", nil
}
