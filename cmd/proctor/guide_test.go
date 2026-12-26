package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (p *project) read(name string) string {
	p.t.Helper()
	text, err := os.ReadFile(filepath.Join(p.dir, name))
	if err != nil {
		p.t.Fatal(err)
	}
	return string(text)
}

func TestInitTellsAgentsAboutTheGate(t *testing.T) {
	p := newProject(t)
	p.contains(p.ok(p.proctor("init")), "AGENTS.md and CLAUDE.md")
	p.contains(p.read("AGENTS.md"), "proctor check", "proctor approve")
	if got := p.read("CLAUDE.md"); got != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md is %q", got)
	}
	if out := p.ok(p.proctor("init")); strings.Contains(out, "AGENTS.md") {
		t.Errorf("wrote the guide again:\n%s", out)
	}

	// An older guide is replaced, and what is around it stays.
	write(t, filepath.Join(p.dir, "AGENTS.md"), "# Mine\n\n<!-- proctor:start -->\nold\n<!-- proctor:end -->\n\nAlso mine\n")
	p.ok(p.proctor("init"))
	text := p.read("AGENTS.md")
	p.contains(text, "# Mine\n\n<!-- proctor:start -->\n## Landing", "<!-- proctor:end -->\n\nAlso mine\n")
	if strings.Contains(text, "old") {
		t.Errorf("the old guide is still there:\n%s", text)
	}
}

func TestInitKeepsExistingInstructions(t *testing.T) {
	p := newProject(t)
	write(t, filepath.Join(p.dir, "AGENTS.md"), "Land work with proctor, like this.\n")
	write(t, filepath.Join(p.dir, "CLAUDE.md"), "Use tabs.\r\n")
	p.ok(p.proctor("init"))
	if got := p.read("AGENTS.md"); got != "Land work with proctor, like this.\n" {
		t.Errorf("AGENTS.md is %q", got)
	}
	text := p.read("CLAUDE.md")
	p.contains(text, "Use tabs.\r\n\r\n<!-- proctor:start -->\r\n")
	if strings.Count(text, "\n") != strings.Count(text, "\r\n") {
		t.Errorf("mixed line endings: %q", text)
	}
}

func TestFailedCheckKeepsItsOutput(t *testing.T) {
	p := gated(t, "long: seq 1 100; test ! -e broken\n")
	p.ok(p.proctor("check"))
	p.commit("break it", map[string]string{"broken": ""})
	r := p.proctor("check")
	p.fails(r, "more lines above", "Full output: ")
	found, err := filepath.Glob(filepath.Join(p.gatePath(), "checks", "*", "long.log"))
	if err != nil || len(found) != 1 {
		t.Fatalf("want one log, got %v, %v", found, err)
	}
	text, err := os.ReadFile(found[0])
	if err != nil || !strings.HasPrefix(string(text), "1\n2\n") {
		t.Errorf("log is %q, %v", text, err)
	}
}

// The starter file suggests this check, so it has to work as written.
func TestStarterEmailCheck(t *testing.T) {
	p := newProject(t)
	p.ok(p.proctor("init"))
	_, line, ok := strings.Cut(p.read(".proctor/checks"), "#   emails: ")
	if !ok {
		t.Fatal("no example for email addresses")
	}
	line, _, _ = strings.Cut(line, "\n")
	p.approve(p.commit("add checks", map[string]string{".proctor/checks": "emails: " + line + "\n"}))
	p.fails(p.push("main"), "emails failed", "test@example.com")
	p.git("config", "user.email", "1+me@users.noreply.github.com")
	p.git("commit", "--quiet", "--amend", "--reset-author", "--no-edit")
	p.ok(p.push("main"))
}
