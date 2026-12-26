package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/lock"
	"github.com/dijgrid/proctor/internal/ui"
)

const (
	queuePoll = 200 * time.Millisecond
	// settleTime is how long git may take to move main after the hook.
	settleTime = 5 * time.Second
)

// turn is this process's right to run checks for a landing. Only one process
// on the computer has it, so that landings do not slow each other down until
// tests time out, or fight over ports and databases.
type turn struct {
	file     string
	gatePath string
	commit   string
	held     *lock.Lock
}

// takeTurn waits until no other landing is running, in any project. It then
// makes sure that main is still where the push expects it, because otherwise
// git would refuse the push after all the checks.
//
// The turn ends with the process and not before, so that the next one can tell
// from the file what main is about to become.
func takeTurn(ctx context.Context, p *ui.Printer, gatePath string, u refUpdate) (*turn, error) {
	home := filepath.Dir(filepath.Dir(gatePath))
	t := &turn{file: filepath.Join(home, "queue"), gatePath: gatePath, commit: u.new}
	var stop func()
	for t.held == nil {
		var err error
		if t.held, err = lock.Try(t.file); err != nil {
			return nil, err
		}
		if t.held != nil {
			break
		}
		if stop == nil {
			what := "another landing"
			if gate, _, _ := t.read(); gate != "" {
				what = "a landing in " + projectName(gate)
			}
			p.Item("⏳", "Waiting for "+what+" to finish, because only one runs at a time")
			stop = p.Running("waiting", 0)
			defer func() { stop() }()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(queuePoll):
		}
	}

	gate := git.At(gatePath)
	previous, next, passed := t.read()
	var now string
	for deadline := time.Now().Add(settleTime); ; time.Sleep(queuePoll) {
		var err error
		if now, err = gate.Commit(ctx, branchRef); err != nil {
			return nil, err
		}
		if !passed || previous != gatePath || now == next || time.Now().After(deadline) {
			break
		}
	}
	if err := t.write(false); err != nil {
		return nil, err
	}
	if now != u.old && !(now == "" && u.creates()) {
		return nil, &problem{what: "Push refused: " + app.Branch + " has moved on while this waited.",
			hint: "Merge the new " + app.Branch + " and push again, or let this do both:", steps: []string{app.Command + " land"}}
	}
	return t, nil
}

// passed announces that main is about to become the turn's commit.
func (t *turn) passed() error { return t.write(true) }

func (t *turn) write(passed bool) error {
	state := "checking"
	if passed {
		state = "passed"
	}
	return os.WriteFile(t.file, []byte(strings.Join([]string{t.gatePath, t.commit, state}, "\n")), 0o644)
}

func (t *turn) read() (gatePath, commit string, passed bool) {
	text, err := os.ReadFile(t.file)
	lines := strings.Split(string(text), "\n")
	if err != nil || len(lines) != 3 {
		return "", "", false
	}
	return lines[0], lines[1], lines[2] == "passed"
}
