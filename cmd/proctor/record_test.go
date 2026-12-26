package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResultsAreRecorded(t *testing.T) {
	p := gated(t, "hello: echo hello; test ! -e broken\nlater: true\n")
	runs := func() []string {
		t.Helper()
		// The gate prints its real path. On macOS, the temporary directory is
		// behind a symlink.
		gate, err := filepath.EvalSymlinks(p.gatePath())
		if err != nil {
			t.Fatal(err)
		}
		found, err := filepath.Glob(filepath.Join(gate, "runs", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	p.commit("break it", map[string]string{"broken": ""})
	r := p.push("main")
	refused := runs()
	if len(refused) != 1 {
		t.Fatalf("want one record, got %v", refused)
	}
	p.fails(r, "Full output: "+refused[0])
	result, err := os.ReadFile(filepath.Join(refused[0], "result"))
	if err != nil {
		t.Fatal(err)
	}
	p.contains(string(result), "Result: refused", "Reason: hello failed with exit code 1",
		"Check: hello failed in", "Check: later not run", "break it")
	if p.gateRef("refs/notes/proctor") != "" {
		t.Error("a refused push left a note")
	}
	if err := os.Chtimes(refused[0], time.Time{}, time.Now().AddDate(0, 0, -91)); err != nil {
		t.Fatal(err)
	}

	// Two commits land together. The checks ran on the last one.
	p.git("rm", "--quiet", "broken")
	p.approve(p.commit("fix it", map[string]string{".proctor/checks": "hello: echo hello\n"}))
	p.ok(p.push("main"))
	p.git("fetch", "--quiet", "gate")
	log := p.git("log", "-2")
	p.contains(log, "Notes (proctor):", "Result: passed", "Check: hello passed in", "Approved: .proctor/checks", "Log: ")
	if strings.Count(log, "Result:") != 1 {
		t.Errorf("want one result in:\n%s", log)
	}
	accepted := runs()
	if len(accepted) != 1 || accepted[0] == refused[0] {
		t.Fatalf("want only the new record, got %v", accepted)
	}
	p.contains(p.git("log", "-1"), filepath.Base(accepted[0]))
	output, err := os.ReadFile(filepath.Join(accepted[0], "hello.log"))
	if err != nil || string(output) != "hello\n" {
		t.Errorf("log is %q, %v", output, err)
	}
}

func TestUnapprovedPushIsRecorded(t *testing.T) {
	p := gated(t, "a: true\n")
	p.commit("weaken", map[string]string{".proctor/checks": "b: true\n"})
	p.fails(p.push("main"), "without approval")
	found, err := filepath.Glob(filepath.Join(p.gatePath(), "runs", "*", "result"))
	if err != nil || len(found) != 1 {
		t.Fatalf("got %v, %v", found, err)
	}
	text, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	p.contains(string(text), "Result: refused", "without approval: .proctor/checks", "weaken")
}

func TestInitDoesNotRepeatItsSettings(t *testing.T) {
	p := gated(t, "a: true\n")
	p.ok(p.proctor("init"))
	if got := p.git("config", "--get-all", "remote.gate.fetch"); strings.Count(got, "\n") != 1 {
		t.Errorf("fetch settings are:\n%s", got)
	}
	// Fetching works before there are any results, and prints no warnings.
	if out := p.git("fetch", "gate") + p.git("log", "-1"); strings.Contains(out, "warning") {
		t.Errorf("unexpected warning:\n%s", out)
	}
}
