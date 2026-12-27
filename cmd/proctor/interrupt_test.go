package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/dijgrid/proctor/internal/lock"
)

// busy is a check that starts a program which outlives its shell and keeps
// writing to the checkout, where it cannot be deleted for long.
const busy = `busy: sh -c 'while :; do mkdir -p out; date > out/$$; date > "$PROCTOR_HOME/alive"; sleep 0.1; done' & wait` + "\n"

// interrupted starts a command that runs checks, ends it with stop, and makes
// sure that nothing is left of them.
func interrupted(t *testing.T, checks string, command func(*project) *exec.Cmd, stop func(*project, *os.Process) error) {
	t.Helper()
	p := newProject(t)
	tmp := t.TempDir()
	p.env = append(p.env, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	p.commit("add checks", map[string]string{".proctor/checks": checks})
	p.ok(p.proctor("init"))
	p.commit("second", map[string]string{"file.txt": "two\n"})

	cmd := command(p)
	cmd.Dir, cmd.Env = p.dir, p.env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	alive := filepath.Join(p.home, "alive")
	p.waitUntil("the check runs", func() bool { return exists(alive) })
	if err := stop(p, cmd.Process); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Error("an interrupted command succeeded")
	}
	p.waitUntil("the checkout is gone", func() bool { return len(checkouts(t, tmp)) == 0 })
	p.waitUntil("the check's program has stopped", func() bool {
		os.Remove(alive)
		time.Sleep(time.Second)
		return !exists(alive)
	})
}

func checkouts(t *testing.T, tmp string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(tmp, "proctor-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func check(*project) *exec.Cmd { return exec.Command(binary, "check") }

func signal(s os.Signal) func(*project, *os.Process) error {
	return func(_ *project, process *os.Process) error { return process.Signal(s) }
}

func TestInterruptedCheckLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send an interrupt to one process")
	}
	interrupted(t, busy, check, signal(os.Interrupt))
}

func TestStubbornCheckIsStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no signal to ignore")
	}
	interrupted(t, "stubborn: trap '' TERM INT; "+busy[len("busy: "):], check, signal(syscall.SIGTERM))
}

func TestKilledCheckLeavesNothing(t *testing.T) {
	interrupted(t, busy, check, signal(os.Kill))
}

func TestStoppedLandingLeavesNothing(t *testing.T) {
	land := func(*project) *exec.Cmd { return exec.Command(binary, "land") }
	interrupted(t, busy, land, func(p *project, _ *os.Process) error { return p.proctor("land", "--stop").err })
}

func TestLeftoverCheckoutsAreDeleted(t *testing.T) {
	p := gated(t, "ok: true\n")
	tmp := t.TempDir()
	p.env = append(p.env, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	leftover, used := filepath.Join(tmp, "proctor-checkout-1"), filepath.Join(tmp, "proctor-checkout-2")
	other := filepath.Join(tmp, "proctor-checkout-notes")
	for _, dir := range []string{leftover, used} {
		write(t, filepath.Join(dir, ".in-use"), "")
		write(t, filepath.Join(dir, "demo", "file"), "")
	}
	write(t, filepath.Join(other, "file"), "")
	held, err := lock.Try(filepath.Join(used, ".in-use"))
	if err != nil || held == nil {
		t.Fatal(held, err)
	}
	defer held.Release()
	p.ok(p.proctor("check"))
	if exists(leftover) {
		t.Error("a checkout without a process is still there")
	}
	if !exists(filepath.Join(used, "demo", "file")) || !exists(other) {
		t.Error("deleted something else")
	}
}
