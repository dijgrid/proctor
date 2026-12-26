package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/landing"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

// runStatus shows what the gate is doing and what it decided last.
func runStatus(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	wait := flags.Bool("wait", false, "")
	branches, err := parseMixed(flags, args)
	if err != nil {
		return err
	}
	if len(branches) > 0 && !*wait {
		return usage("status takes a branch only with --wait")
	}
	if len(branches) > 1 {
		return usage("name one branch at a time")
	}
	repo, err := openProject(ctx)
	if err != nil {
		return err
	}
	found, err := findGate(ctx, repo)
	if err != nil {
		return err
	}
	landings, err := landing.List(found.path)
	if err != nil {
		return err
	}
	p := ui.New(os.Stdout)
	if *wait {
		return waitFor(ctx, p, repo, landings, branches)
	}

	p.Title("Status", found.project())
	gate := git.At(found.path)
	if head, err := gate.Commit(ctx, branchRef); err != nil {
		return err
	} else if head != "" {
		p.Line(app.Branch + " is at " + describe(ctx, gate, head))
	}
	p.Blank()

	running := false
	for _, l := range landings {
		if l.Running() {
			running = true
			p.Item("⏳", "Landing "+spoken(l.Label)+" for "+ui.Duration(time.Since(l.Started)))
			if line := l.LastLine(); line != "" {
				p.Line(p.Dim("│ ") + ui.Strip(line))
			}
		}
	}
	if running {
		p.Steps("To follow it to the end:", app.Command+" status --wait")
	}
	last, err := record.Last(found.path)
	if err != nil {
		return err
	}
	shown := false
	for _, l := range landings {
		done, code, ended, err := l.Result()
		if !done {
			continue
		}
		// A landing can fail before it reaches the gate, for example because
		// of a conflict. The gate's own record says more about the others.
		if code != 0 && (last == nil || last.Ended.Before(l.Started)) {
			shown = true
			what := " did not land, "
			if errors.Is(err, landing.ErrGone) {
				what = " was stopped while landing, "
			}
			p.Item("❌", spoken(l.Label)+what+ago(ended))
			p.Line("Full output: " + l.Output())
		}
		break
	}
	switch {
	case shown:
	case last == nil:
		if !running {
			p.Line("Nothing has been pushed to " + app.Branch + " yet.")
		}
	case last.Reason == "":
		p.Item("✅", "The last push to "+app.Branch+" was accepted, "+ago(last.Ended))
	default:
		p.Item("❌", "The last push to "+app.Branch+" was refused, "+ago(last.Ended)+": "+last.Reason)
		if last.Commit != "" {
			p.Line(last.Commit)
		}
		p.Line("Full output: " + last.Dir)
	}
	if m, err := mirrorOf(ctx, gate); err == nil && m != nil {
		if pending, err := m.Pending(ctx); err == nil && pending != "" {
			p.Warn(m.String() + " does not have the latest " + app.Branch + " yet. To copy it now:")
			p.Line("  " + p.Cyan(app.Command+" mirror"))
		}
	}
	return nil
}

// waitFor follows a landing: the one for the named branch, or else for the
// current one, or else the latest.
func waitFor(ctx context.Context, p *ui.Printer, repo git.Repo, landings []*landing.Landing, branches []string) error {
	current, _ := repo.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if len(branches) > 0 {
		current = branches[0]
	}
	var choice *landing.Landing
	for _, l := range landings {
		if l.Label == current {
			choice = l
			break
		}
	}
	if len(branches) == 0 && (choice == nil || !choice.Running()) {
		// Another one that is still running is more likely to be meant.
		for _, l := range landings {
			if choice == nil || l.Running() {
				choice = l
				break
			}
		}
	}
	if choice == nil {
		return &problem{what: "There is no landing to wait for.", hint: "Start one:", steps: []string{app.Command + " land"}}
	}
	return follow(ctx, p, choice)
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return ui.Count(int(d/time.Minute), "minute") + " ago"
	case d < 48*time.Hour:
		return ui.Count(int(d/time.Hour), "hour") + " ago"
	}
	return "on " + t.Format("2 January")
}
