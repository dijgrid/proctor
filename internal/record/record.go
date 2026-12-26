// Package record keeps what the gate decided about each push to main.
//
// Every push gets a directory next to the gate with the full output of its
// checks and a short result. The result of an accepted push is also attached
// to its commit as a git note. A refused commit never enters the repository,
// so its result stays in the directory.
package record

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
)

const (
	// NotesRef holds the results.
	NotesRef = "refs/notes/" + app.Product
	// NotesPattern matches NotesRef. Git complains about a missing ref that is
	// named exactly, but not about a pattern that matches nothing.
	NotesPattern = NotesRef + "*"

	resultFile = "result"
	// keep is how long the output of old checks is kept. The results in git
	// notes are kept for good.
	keep = 90 * 24 * time.Hour
)

// Run is the record of one push.
type Run struct {
	// Dir is where the output of the checks goes.
	Dir   string
	start time.Time
	lines []string
}

func runsDir(gate string) string { return filepath.Join(gate, "runs") }

// Start begins the record of a push and clears out old ones.
func Start(gate, commit string) (*Run, error) { return start(runsDir(gate), commit) }

// StartCheck makes a place for the output of the check command. It is apart
// from the records of pushes, because the gate decided nothing.
func StartCheck(gate, commit string) (*Run, error) {
	return start(filepath.Join(gate, "checks"), commit)
}

// LandingsDir holds the landings that ran in the background, next to the gate.
const LandingsDir = "landings"

// StartLanding makes a place for one of those.
func StartLanding(gate, commit string) (*Run, error) {
	return start(filepath.Join(gate, LandingsDir), commit)
}

func start(parent, commit string) (*Run, error) {
	now := time.Now()
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	prune(parent, now.Add(-keep))
	dir, err := os.MkdirTemp(parent, now.UTC().Format("20060102-150405")+"-"+commit+"-")
	if err != nil {
		return nil, err
	}
	return &Run{Dir: dir, start: now}, nil
}

// Restart sets the clock back to zero, once a push has waited for its turn.
func (r *Run) Restart() { r.start = time.Now() }

// Took is the time on the clock.
func (r *Run) Took() time.Duration { return time.Since(r.start) }

// Add adds a line to the result.
func (r *Run) Add(name, value string) {
	r.lines = append(r.lines, name+": "+strings.ReplaceAll(value, "\n", " "))
}

// Finish writes the result. reason says why the push was refused, and is empty
// if it was accepted.
func (r *Run) Finish(reason string, took string) error {
	head := []string{"Result: passed"}
	if reason != "" {
		head = []string{"Result: refused", "Reason: " + strings.ReplaceAll(reason, "\n", " ")}
	}
	head = append(head, "Checked: "+r.start.UTC().Format(time.RFC3339), "Duration: "+took)
	lines := append(head, r.lines...)
	lines = append(lines, "Log: "+filepath.Base(r.Dir))
	return os.WriteFile(filepath.Join(r.Dir, resultFile), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// Result is how a push ended.
type Result struct {
	Dir    string
	Reason string // Why it was refused, or "".
	Commit string // The refused commit.
	Ended  time.Time
}

// Last returns the result of the latest push to main, or nil if there is none.
func Last(gate string) (*Result, error) {
	found, err := filepath.Glob(filepath.Join(runsDir(gate), "*", resultFile))
	if err != nil {
		return nil, err
	}
	var last *Result
	for _, file := range found {
		if info, err := os.Stat(file); err == nil && (last == nil || info.ModTime().After(last.Ended)) {
			last = &Result{Dir: filepath.Dir(file), Ended: info.ModTime()}
		}
	}
	if last == nil {
		return nil, nil
	}
	text, err := os.ReadFile(filepath.Join(last.Dir, resultFile))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(text), "\n") {
		switch name, value, _ := strings.Cut(line, ": "); name {
		case "Reason":
			last.Reason = value
		case "Commit":
			last.Commit = value
		}
	}
	return last, nil
}

// Discard deletes a record that is not worth keeping.
func (r *Run) Discard() { _ = os.RemoveAll(r.Dir) }

// prune deletes records from before a time. A failure only costs space.
func prune(parent string, before time.Time) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().Before(before) {
			_ = os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
}

// Publish attaches the result of an accepted push to its commit. It has to run
// after the push, because git allows no other ref updates during one.
func Publish(ctx context.Context, gate, commit string) error {
	found, err := filepath.Glob(filepath.Join(runsDir(gate), "*-"+commit+"-*", resultFile))
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return errors.New("there is no result for " + commit)
	}
	sort.Strings(found) // The names start with the time, so the latest is last.
	repo := git.At(gate)
	for attempt := 1; ; attempt++ {
		_, err = repo.Run(ctx, "-c", "user.name="+app.Product, "-c", "user.email="+app.Product+"@localhost",
			"notes", "--ref="+NotesRef, "add", "--force", "--file="+found[len(found)-1], commit)
		if err == nil || attempt == 5 {
			break
		}
		// Another push may be writing its own note.
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("cannot write the git note: %w", err)
	}
	return nil
}
