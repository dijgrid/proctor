package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPassIsReused(t *testing.T) {
	p := gated(t, "count: echo x >> \"$PROCTOR_HOME/count\"; test ! -e broken\n")
	ran := func(want int, when string) {
		t.Helper()
		text, _ := os.ReadFile(filepath.Join(p.home, "count"))
		if got := strings.Count(string(text), "x"); got != want {
			t.Errorf("%s, the check had run %d times; want %d", when, got, want)
		}
	}
	p.commit("one", map[string]string{"one": ""})
	p.ok(p.proctor("check"))
	p.contains(p.ok(p.proctor("land")), "1 check passed in proctor check just now", "main is on main")
	ran(1, "after landing what was checked")
	p.git("fetch", "--quiet", "gate")
	p.contains(p.git("log", "-1"), "Result: passed", "Check: count passed in", "Reused: ")

	// A new commit has not been checked, and neither has one that failed.
	p.commit("two", map[string]string{"two": ""})
	p.ok(p.push("main"))
	ran(2, "after a new commit")
	p.commit("broken", map[string]string{"broken": ""})
	p.fails(p.proctor("check"))
	p.fails(p.push("main"), "count failed")
	ran(4, "after a failure")
	p.git("reset", "--quiet", "--hard", "HEAD~1")

	// If main has moved, the pass was for something else.
	p.git("switch", "--quiet", "--create", "feature")
	p.commit("feature", map[string]string{"feature": ""})
	p.ok(p.proctor("check"))
	p.git("switch", "--quiet", "main")
	p.commit("three", map[string]string{"three": ""})
	p.ok(p.push("main"))
	p.ok(p.proctor("land", "feature"))
	ran(7, "after main moved")

	// A pass does not last.
	p.git("fetch", "--quiet", "gate")
	p.git("reset", "--quiet", "--hard", "gate/main")
	p.commit("four", map[string]string{"four": ""})
	p.ok(p.proctor("check"))
	passes, _ := filepath.Glob(filepath.Join(p.gatePath(), "passes", "*"))
	for _, pass := range passes {
		if err := os.Chtimes(pass, time.Time{}, time.Now().Add(-25*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	p.ok(p.push("main"))
	ran(9, "after a day")
}

func TestPassDoesNotReplaceApproval(t *testing.T) {
	p := gated(t, "a: true\n")
	p.commit("weaken", map[string]string{".proctor/checks": "b: true\n"})
	p.fails(p.proctor("check"), "1 check passed", "Not ready to land")
	p.fails(p.push("main"), "without approval")
}
