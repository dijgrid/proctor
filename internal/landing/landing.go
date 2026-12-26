// Package landing keeps track of landings that run in the background.
//
// Each has a directory next to the gate with what is being landed, the output
// so far and, at the end, the exit code. A lock shows that its process is still
// there, so nothing has to stay running for others to follow it.
package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/lock"
	"github.com/dijgrid/proctor/internal/record"
)

const (
	aboutFile  = "about"
	outputFile = "output"
	exitFile   = "exit"
	lockFile   = "lock"
	pidFile    = "pid"

	// startTime is how long a new process may take to appear.
	startTime = 10 * time.Second
	poll      = 200 * time.Millisecond
)

// ErrGone means that a landing's process ended without a result.
var ErrGone = errors.New("the landing stopped before it had a result")

// Landing is one attempt to land a branch.
type Landing struct {
	Dir     string
	Label   string // The branch, as the person named it.
	Commit  string // The latest commit of the branch.
	Started time.Time

	held *lock.Lock // Set in the process that does the landing.
}

// New makes the directory for a landing.
func New(gate, label, commit string) (*Landing, error) {
	run, err := record.StartLanding(gate, commit)
	if err != nil {
		return nil, err
	}
	l := &Landing{Dir: run.Dir, Label: label, Commit: commit, Started: time.Now()}
	return l, os.WriteFile(l.file(aboutFile), []byte(commit+"\n"+label+"\n"), 0o644)
}

func (l *Landing) file(name string) string { return filepath.Join(l.Dir, name) }

// Output is the file with everything the landing printed.
func (l *Landing) Output() string { return l.file(outputFile) }

// Open reads a landing's directory.
func Open(dir string) (*Landing, error) {
	about := filepath.Join(dir, aboutFile)
	text, err := os.ReadFile(about)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(about)
	if err != nil {
		return nil, err
	}
	commit, label, ok := strings.Cut(strings.TrimRight(string(text), "\n"), "\n")
	if !ok {
		return nil, fmt.Errorf("%s is incomplete", about)
	}
	return &Landing{Dir: dir, Label: label, Commit: commit, Started: info.ModTime()}, nil
}

// List returns a gate's landings, the latest first.
func List(gate string) ([]*Landing, error) {
	dirs, err := filepath.Glob(filepath.Join(gate, record.LandingsDir, "*"))
	if err != nil {
		return nil, err
	}
	var list []*Landing
	for _, dir := range dirs {
		if l, err := Open(dir); err == nil {
			list = append(list, l)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Started.After(list[j].Started) })
	return list, nil
}

// Hold marks the landing as running until this process ends.
func (l *Landing) Hold() error {
	if err := os.WriteFile(l.file(pidFile), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return err
	}
	// Someone who looks at the landing takes the lock for an instant too.
	for deadline := time.Now().Add(startTime / 2); ; time.Sleep(poll / 10) {
		var err error
		if l.held, err = lock.Try(l.file(lockFile)); err != nil || l.held != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("this landing is already running")
		}
	}
}

// Finish stores the exit code.
func (l *Landing) Finish(code int) error {
	// Renamed into place, so that nobody reads half of it.
	if err := os.WriteFile(l.file(exitFile+".new"), []byte(strconv.Itoa(code)), 0o644); err != nil {
		return err
	}
	return os.Rename(l.file(exitFile+".new"), l.file(exitFile))
}

// Result returns the exit code once the landing is done, and the time it
// ended. The error is ErrGone if there will never be a code.
func (l *Landing) Result() (done bool, code int, ended time.Time, err error) {
	read := func() bool {
		text, readErr := os.ReadFile(l.file(exitFile))
		if readErr != nil {
			return false
		}
		if info, statErr := os.Stat(l.file(exitFile)); statErr == nil {
			ended = info.ModTime()
		}
		code, err = strconv.Atoi(string(text))
		return true
	}
	if read() {
		return true, code, ended, err
	}
	if time.Since(l.Started) < startTime {
		return false, 0, ended, nil // Its process may not have the lock yet.
	}
	if _, statErr := os.Stat(l.file(lockFile)); errors.Is(statErr, fs.ErrNotExist) {
		return true, 1, l.Started, ErrGone
	}
	held, err := lock.Try(l.file(lockFile))
	if err != nil || held == nil {
		return false, 0, ended, err
	}
	held.Release()
	if read() { // It ended just now.
		return true, code, ended, err
	}
	return true, 1, l.Started, ErrGone
}

// Running reports whether the landing is still going.
func (l *Landing) Running() bool {
	done, _, _, err := l.Result()
	return !done && err == nil
}

// Follow copies the landing's output to w until the landing ends, and returns
// its exit code.
func (l *Landing) Follow(ctx context.Context, w io.Writer) (int, error) {
	var out *os.File
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	for {
		done, code, _, err := l.Result()
		if err != nil && !errors.Is(err, ErrGone) {
			return 1, err
		}
		if out == nil {
			if f, openErr := os.Open(l.Output()); openErr == nil {
				out = f
			}
		}
		if out != nil {
			if _, copyErr := io.Copy(w, out); copyErr != nil {
				return 1, copyErr
			}
		}
		if done {
			return code, err
		}
		select {
		case <-ctx.Done():
			return 1, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// LastLine returns the latest line of the output.
func (l *Landing) LastLine() string {
	text, err := os.ReadFile(l.Output())
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Stop ends the landing with everything it started, and waits until it is gone.
func (l *Landing) Stop(ctx context.Context) error {
	text, err := os.ReadFile(l.file(pidFile))
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(string(text))
	if err != nil {
		return err
	}
	if !l.Running() { // The process ID may belong to another program by now.
		return nil
	}
	if err := stopTree(pid); err != nil {
		return err
	}
	for deadline := time.Now().Add(startTime); l.Running(); {
		if time.Now().After(deadline) {
			return errors.New("it did not stop")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
	return nil
}
