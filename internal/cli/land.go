package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/landing"
	"github.com/dijgrid/proctor/internal/ui"
)

// landAttempts is how often a landing starts over because main moved.
const landAttempts = 5

// runLand lands a branch in the background and follows it. The background part
// goes on if this one is stopped, as agents' tools do with a command that takes
// long.
func runLand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("land", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	stop := flags.Bool("stop", false, "")
	launch := flags.String("launch", "", "") // These two are for this program only.
	work := flags.String("work", "", "")
	branches, err := parseMixed(flags, args)
	if err != nil {
		return err
	}
	switch {
	case *launch != "":
		return launchLanding(*launch)
	case *work != "":
		return workOnLanding(ctx, *work)
	}

	c, err := locate(ctx, branches)
	if err != nil {
		return err
	}
	p := ui.New(os.Stdout)
	running, err := runningLandings(c.gate.path)
	if err != nil {
		return err
	}
	if *stop {
		for _, l := range running {
			if l.Label == c.label {
				if err := l.Stop(ctx); err != nil {
					return fmt.Errorf("cannot stop the landing of %s: %w", c.label, err)
				}
				git.Sweep() // Windows gave it no chance to delete its checkouts.
				p.Good("Stopped landing " + spoken(c.label))
				return nil
			}
		}
		return &problem{what: spoken(c.label) + " is not being landed now.", hint: "See what is:", steps: []string{app.Command + " status"}}
	}
	for _, l := range running {
		if l.Commit == c.commit {
			p.Item("⏳", "Already landing "+spoken(l.Label)+", so this follows it")
			return follow(ctx, p, l)
		}
	}
	if landed, err := c.landed(ctx); err != nil {
		return err
	} else if landed {
		p.Good(spoken(c.label) + " is already on " + app.Branch)
		return nil
	}

	l, err := landing.New(c.gate.path, c.label, c.commit)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "land", "--launch", l.Dir)
	cmd.Dir, cmd.Env = c.repo.Dir, git.CleanEnv()
	if p.Colorful() {
		cmd.Env = append(cmd.Env, "CLICOLOR_FORCE=1")
	}
	landing.Detach(cmd)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cannot start the landing: %w", err)
	}
	return follow(ctx, p, l)
}

// launchLanding starts the process that does the work and leaves it on its own.
// Tools that stop a command look for its children, and this step in between
// means that the work is not one of them.
func launchLanding(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	l, err := landing.Open(dir)
	if err != nil {
		return err
	}
	out, err := os.Create(l.Output())
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(self, "land", "--work", dir)
	cmd.Stdout, cmd.Stderr = out, out
	landing.Detach(cmd)
	return cmd.Start()
}

// workOnLanding does the landing and stores how it ended.
func workOnLanding(ctx context.Context, dir string) error {
	l, err := landing.Open(dir)
	if err != nil {
		return err
	}
	if err := l.Hold(); err != nil {
		return err
	}
	code := report(ctx, landBranch(ctx, l))
	return errors.Join(l.Finish(code), exitWith(code))
}

func exitWith(code int) error {
	if code == 0 {
		return nil
	}
	return errReported
}

// follow shows a landing until it ends, and fails if the landing did.
func follow(ctx context.Context, p *ui.Printer, l *landing.Landing) error {
	if l.Running() {
		p.Line(p.Dim("This goes on if you are cut off. To pick it up again: " + app.Command + " status --wait"))
		p.Blank()
	}
	code, err := l.Follow(ctx, p.Plain())
	if ctx.Err() != nil {
		p.Blank()
		p.Item("⏳", spoken(l.Label)+" is still landing in the background")
		p.Steps("To follow or stop it:", app.Command+" status --wait", app.Command+" land --stop "+quote(l.Label))
		return errReported
	}
	if errors.Is(err, landing.ErrGone) {
		return &problem{what: "The landing of " + spoken(l.Label) + " was stopped before it had a result.",
			hint: "Start it again:", steps: []string{app.Command + " land " + quote(l.Label)}}
	}
	if err != nil {
		return err
	}
	return exitWith(code)
}

func runningLandings(gatePath string) ([]*landing.Landing, error) {
	list, err := landing.List(gatePath)
	if err != nil {
		return nil, err
	}
	var running []*landing.Landing
	for _, l := range list {
		if l.Running() {
			running = append(running, l)
		}
	}
	return running, nil
}

// landBranch merges a branch with main and pushes the result to the gate, which
// decides. If main moves in the meantime, it starts over.
func landBranch(ctx context.Context, l *landing.Landing) error {
	p := ui.New(os.Stdout)
	for attempt := 1; ; attempt++ {
		c, err := connect(ctx)
		if err != nil {
			return err
		}
		c.label, c.commit = l.Label, l.Commit
		if landed, err := c.landed(ctx); err != nil {
			return err
		} else if landed {
			p.Good(spoken(c.label) + " is already on " + app.Branch)
			return nil
		}
		pushed, err := landOnce(ctx, p, c)
		if err != nil || pushed {
			return err
		}
		if err := c.fetch(ctx); err != nil {
			return err
		}
		if now, err := c.gateMain(ctx); err != nil {
			return err
		} else if now == c.main || attempt == landAttempts {
			return errReported // The gate has said why.
		}
		p.Blank()
		p.Item("🔁", app.Branch+" has moved on, so this starts over with the new one")
		p.Blank()
	}
}

// landOnce makes one attempt, and reports whether the gate accepted it.
func landOnce(ctx context.Context, p *ui.Printer, c *candidate) (pushed bool, err error) {
	if err := c.open(ctx, p, "Landing"); err != nil {
		return false, err
	}
	defer closeCheckout(p, c.checkout)
	change, err := approval.Compare(ctx, c.checkout.Repo, c.gate.project(), c.main, "HEAD")
	if err != nil {
		return false, err
	}
	if change != nil {
		if approved, err := change.Approved(ctx, c.gate.path); err != nil {
			return false, err
		} else if !approved {
			showProtected(p, change, false)
			p.Blank()
			p.Bad("Not landed: it needs approval first")
			askForApproval(p, "cd "+quote(c.repo.Dir), app.Command+" approve "+quote(c.label))
			return false, errReported
		}
	}
	if err := c.sendLFS(ctx); err != nil {
		return false, err
	}

	fromGate, fromGit := &sideband{w: p.Writer()}, &bytes.Buffer{}
	fromGate.other = fromGit
	cmd := exec.CommandContext(ctx, "git", "push", "--no-verify", filepath.ToSlash(c.gate.path), "HEAD:"+branchRef)
	cmd.Dir, cmd.Env = c.checkout.Dir, append(git.CleanEnv(), "LC_ALL=C")
	cmd.Stdout, cmd.Stderr = fromGate, fromGate
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	fromGate.flush()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if !fromGate.used {
			p.Bad("Could not push to the gate:")
			p.Output(fromGit.String())
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p.Good(spoken(c.label) + " is on " + app.Branch)
	if c.behind {
		p.Steps("It was merged with the latest "+app.Branch+". To bring your branch up to date:", c.mergeSteps()...)
	}
	return true, nil
}

// sideband takes git push's output apart. What the gate said goes to w without
// the prefix that git puts in front of each line, and the rest to other.
type sideband struct {
	w, other io.Writer
	line     []byte
	used     bool
}

func (s *sideband) Write(data []byte) (int, error) {
	for _, b := range data {
		if s.line = append(s.line, b); b == '\n' {
			s.flush()
		}
	}
	return len(data), nil
}

func (s *sideband) flush() {
	line := strings.TrimRight(string(s.line), " \r\n")
	s.line = nil
	if text, ok := strings.CutPrefix(line, "remote:"); ok {
		s.used = true
		fmt.Fprintln(s.w, strings.TrimPrefix(text, " "))
	} else if line != "" {
		fmt.Fprintln(s.other, line)
	}
}
