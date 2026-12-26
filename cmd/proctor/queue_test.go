package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOneLandingAtATime(t *testing.T) {
	p := newProject(t)
	// The check fails if another one is running, and waits for a sign to end.
	p.commit("add checks", map[string]string{".proctor/checks": `alone: mkdir "$PROCTOR_HOME/busy"; n=0; while ! test -e "$PROCTOR_HOME/finish" && test $n -lt 200; do sleep 0.1; n=$((n+1)); done; rmdir "$PROCTOR_HOME/busy"` + "\n"})
	p.ok(p.proctor("init"))
	other := newProject(t)
	other.env = append(other.env, "PROCTOR_HOME="+p.home)
	other.commit("add checks", map[string]string{".proctor/checks": "alone: test ! -e \"$PROCTOR_HOME/busy\"\n"})
	other.ok(other.proctor("init", "--name", "other"))
	other.commit("work", map[string]string{"work": ""})

	for _, name := range []string{"a", "b", "c"} {
		p.git("switch", "--quiet", "--create", name, "main")
		p.commit("add "+name, map[string]string{name: ""})
	}
	first := make(chan result)
	go func() { first <- p.proctor("land", "a") }()
	p.waitUntil("the first landing runs", func() bool { return exists(filepath.Join(p.home, "busy")) })

	land, push, elsewhere := make(chan result), make(chan result), make(chan result)
	go func() { land <- p.proctor("land", "b") }()
	go func() { push <- p.push("c:main") }()
	go func() { elsewhere <- other.push("main") }()
	waiting := func() int {
		n := 0
		found, _ := filepath.Glob(filepath.Join(p.home, "gates", "*.git", "runs", "*"))
		for _, dir := range found {
			if !exists(filepath.Join(dir, "result")) {
				n++
			}
		}
		return n
	}
	p.waitUntil("the others wait", func() bool { return waiting() == 4 })
	write(t, filepath.Join(p.home, "finish"), "")

	p.contains(p.ok(<-first), "a is on main")
	p.contains(p.ok(<-land), "Waiting for a landing in demo", "b is on main")
	p.contains(p.ok(<-elsewhere), "Waiting for a landing in demo", "Landing")
	r := <-push
	p.fails(r, "main has moved on while this waited", "proctor land")
	if strings.Contains(r.out, "cannot lock ref") {
		t.Errorf("git refused it, and not the gate:\n%s", r.out)
	}
	p.contains(p.ok(p.run("git", "-C", p.gatePath(), "ls-tree", "--name-only", "main")), "a\n", "b\n")
	if _, err := os.Stat(filepath.Join(p.home, "busy")); err == nil {
		t.Error("a check was left behind")
	}
}
