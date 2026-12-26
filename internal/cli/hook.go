package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/record"
	"github.com/dijgrid/proctor/internal/ui"
)

// refUpdate is one line of a pre-receive hook's input.
type refUpdate struct{ old, new, ref string }

func (u refUpdate) creates() bool { return strings.HasPrefix(u.old, git.ZeroOID) }
func (u refUpdate) deletes() bool { return strings.HasPrefix(u.new, git.ZeroOID) }

// gateHooks are the hooks that setup installs. Git runs both in the gate and
// shows their output to whoever pushed.
var gateHooks = map[string]func(ctx context.Context, gatePath string, updates []refUpdate) error{
	"pre-receive":  preReceive,
	"post-receive": postReceive,
}

func runHook(ctx context.Context, args []string) error {
	if len(args) != 1 || gateHooks[args[0]] == nil {
		return usage("the hook command is only for git to call")
	}
	gatePath, err := os.Getwd()
	if err != nil {
		return err
	}
	updates, err := readUpdates(os.Stdin)
	if err != nil {
		return err
	}
	return gateHooks[args[0]](ctx, gatePath, updates)
}

// preReceive decides whether a push may land. If it fails, git refuses the
// whole push.
func preReceive(ctx context.Context, gatePath string, updates []refUpdate) error {
	p := ui.New(os.Stderr)
	p.Blank()
	p.Title("Gate", projectName(gatePath))

	// Everything that can be refused at once is refused before checks run.
	var landing *refUpdate
	for _, u := range updates {
		if problem := refuse(u); problem != nil {
			return problem
		}
		if u.ref == branchRef {
			landing = &u
		}
	}
	if landing != nil {
		if err := recordLanding(ctx, p, gatePath, *landing); err != nil {
			var reported *reportedError
			if errors.As(err, &reported) && !reported.complete {
				p.Blank()
				p.Bad(fmt.Sprintf("Push refused. %s has not changed.", app.Branch))
				p.Steps("Reproduce it in your clone, on the branch you pushed:", app.Command+" check")
			}
			return err
		}
	}
	for _, u := range updates {
		if name, ok := strings.CutPrefix(u.ref, "refs/heads/"); ok && u.ref != branchRef && !u.deletes() {
			p.Item("📦", "Storing "+name+" without checking it")
			p.Steps("Check it whenever you like:", app.Command+" check "+quote(name))
		}
	}
	p.Blank()
	return nil
}

// postReceive records an accepted push and copies it to the mirror. The push
// has already landed, so a problem here is reported but changes nothing.
func postReceive(ctx context.Context, gatePath string, updates []refUpdate) error {
	for _, u := range updates {
		if u.ref != branchRef {
			continue
		}
		if err := record.Publish(ctx, gatePath, u.new); err != nil {
			ui.New(os.Stderr).Warn("The push landed, but its result could not be recorded: " + err.Error())
		}
	}
	// This also runs for other branches, which gives a mirror that fell behind
	// more chances to catch up.
	updateMirror(ctx, ui.New(os.Stderr), git.At(gatePath))
	return nil
}

func readUpdates(r io.Reader) ([]refUpdate, error) {
	var updates []refUpdate
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		f := strings.SplitN(lines.Text(), " ", 3)
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected input from git: %q", lines.Text())
		}
		updates = append(updates, refUpdate{f[0], f[1], f[2]})
	}
	return updates, lines.Err()
}

// refuse returns the reason an update is never allowed, or nil.
func refuse(u refUpdate) error {
	name, isBranch := strings.CutPrefix(u.ref, "refs/heads/")
	switch {
	case u.ref == branchRef && u.deletes():
		return &problem{what: "Push refused: " + app.Branch + " cannot be deleted."}
	case u.ref != branchRef && strings.EqualFold(u.ref, branchRef):
		// On macOS and Windows, refs/heads/Main is the same file as
		// refs/heads/main, so this would replace main unchecked.
		return &problem{what: fmt.Sprintf("Push refused: %q is too close to %q.", name, app.Branch),
			hint: "Push to a branch with another name."}
	case !isBranch && !strings.HasPrefix(u.ref, "refs/tags/"):
		return &problem{what: "Push refused: the gate only takes branches and tags, not " + u.ref + "."}
	}
	return nil
}

// recordLanding checks a commit and keeps a record of the outcome.
func recordLanding(ctx context.Context, p *ui.Printer, gatePath string, u refUpdate) error {
	run, err := record.Start(gatePath, u.new)
	if err != nil {
		return fmt.Errorf("cannot record this push: %w", err)
	}
	// Until the push is accepted, its objects are in a separate directory that
	// only git commands with the hook's own environment can see.
	incoming := git.Repo{Dir: gatePath, Env: os.Environ()}
	landErr := land(ctx, p, gatePath, incoming, u, run)
	reason := ""
	if landErr != nil {
		reason = landErr.Error()
		// Once the push is refused, this is all that is left of the commit.
		run.Add("Commit", describe(context.WithoutCancel(ctx), incoming, u.new))
	}
	if err := run.Finish(reason, ui.Duration(run.Took())); err != nil && landErr == nil {
		return fmt.Errorf("cannot record this push: %w", err)
	}
	return landErr
}

// land checks a commit that is about to become main.
func land(ctx context.Context, p *ui.Printer, gatePath string, incoming git.Repo, u refUpdate, run *record.Run) error {
	if !u.creates() {
		forward, err := incoming.Test(ctx, "merge-base", "--is-ancestor", u.old, u.new)
		if err != nil {
			return err
		}
		if !forward {
			return &problem{what: "Push refused: it would drop commits that are already on " + app.Branch + ".",
				hint:  "Do not force the push. Merge the latest " + app.Branch + " first, then push again:",
				steps: []string{"git pull --no-rebase " + quote(filepath.ToSlash(gatePath)) + " " + app.Branch}}
		}
	}
	p.Line(describe(ctx, incoming, u.new) + p.Dim(" → "+app.Branch))
	base := u.old
	if u.creates() {
		base = ""
	}
	change, err := approval.Compare(ctx, incoming, projectName(gatePath), base, u.new)
	if err != nil {
		return err
	}
	if change != nil {
		approved, err := change.Approved(ctx, gatePath)
		if err != nil {
			return err
		}
		showProtected(p, change, approved)
		if !approved {
			p.Blank()
			p.Bad(fmt.Sprintf("Push refused. %s has not changed.", app.Branch))
			askForApproval(p, app.Command+" approve "+short(u.new)+"   (in this clone)")
			return &reportedError{reason: "changes protected files without approval: " + strings.Join(change.Paths, ", "), complete: true}
		}
		run.Add("Approved", strings.Join(change.Paths, ", "))
	}
	turn, err := takeTurn(ctx, p, gatePath, u)
	if err != nil {
		return err
	}
	run.Restart()
	p.Blank()

	objects := []string{filepath.Join(gatePath, "objects")}
	if dir := os.Getenv("GIT_OBJECT_DIRECTORY"); dir != "" {
		objects = append(objects, dir)
	}
	checkout, err := git.NewCheckout(ctx, projectName(gatePath), u.new, objects)
	if err != nil {
		return explainLFS(err, "Send it to the gate, then push again. In a clone of the gate, the remote is origin:",
			"git lfs install", "git lfs push --all "+remoteName+" HEAD")
	}
	defer closeCheckout(p, checkout)

	// The checkout is made even if the checks are not run again, because it
	// shows that the gate has everything the commit needs.
	pass, err := record.FindPass(gatePath, base, u.new)
	if err != nil {
		return err
	}
	if pass != nil {
		for _, c := range pass.Checks {
			run.Add("Check", c)
		}
		run.Add("Reused", "the checks ran in "+app.Command+" check at "+pass.Time.UTC().Format(time.RFC3339))
		p.Good(fmt.Sprintf("%s passed in %s check %s, and nothing has changed. Landing %s on %s.",
			ui.Count(len(pass.Checks), "check"), app.Command, ago(pass.Time), short(u.new), app.Branch))
		return turn.passed()
	}

	start := time.Now()
	results, err := exam{checkout, base, u.new, run.Dir, false}.run(ctx, p)
	for _, r := range results {
		run.Add("Check", r.Name+" "+r.Outcome)
	}
	if err != nil {
		if len(results) > 0 {
			p.Line(p.Dim("Full output: " + run.Dir))
		}
		return err
	}
	p.Blank()
	p.Good(fmt.Sprintf("%s passed in %s. Landing %s on %s.",
		ui.Count(len(results), "check"), ui.Duration(time.Since(start)), short(u.new), app.Branch))
	return turn.passed()
}
