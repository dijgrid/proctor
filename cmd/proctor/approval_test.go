package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProtectedFilesNeedApproval(t *testing.T) {
	p := gated(t, "strict: grep -q good file.txt\n")
	head := p.commit("weaken the checks", map[string]string{".proctor/checks": "strict: true\n"})
	p.fails(p.push("main"), "without approval", ".proctor/checks", "Push refused", "ask them to run", "proctor approve "+head[:9])
	// The checks themselves pass, so what is left is up to the person.
	p.fails(p.proctor("check"), "1 check passed", "Not ready to land", "proctor approve main")

	p.approve(head)
	p.contains(p.ok(p.proctor("check")), "with approval")
	p.contains(p.ok(p.push("main")), "with approval", "Landing")
}

func TestApprovalCoversOnlyWhatWasApproved(t *testing.T) {
	p := gated(t, "a: true\n")
	first := p.git("rev-parse", "HEAD")
	p.approve(p.commit("second", map[string]string{".proctor/checks": "b: true\n"}))
	p.commit("third", map[string]string{".proctor/checks": "c: true\n"})
	p.fails(p.push("main"), "without approval")
	p.commit("second again", map[string]string{".proctor/checks": "b: true\n"})
	p.ok(p.push("main"))

	// Going back to the first version is a change of its own, although that
	// version was once on main.
	p.git("checkout", "--quiet", first, "--", ".proctor/checks")
	p.commit("back to the first", nil)
	p.fails(p.push("main"), "without approval")
}

func TestApprovalSurvivesOtherWork(t *testing.T) {
	p := gated(t, "a: true\n")
	p.git("switch", "--quiet", "--create", "feature")
	p.approve(p.commit("new checks", map[string]string{".proctor/checks": "b: true\n"}))
	p.git("switch", "--quiet", "main")
	p.commit("other work", map[string]string{"other": ""})
	p.ok(p.push("main"))
	p.contains(p.ok(p.proctor("check", "feature")), "with approval")
	p.git("switch", "--quiet", "feature")
	p.git("merge", "--quiet", "--no-edit", "main")
	p.ok(p.push("feature:main"))
}

func TestProtectedList(t *testing.T) {
	p := newProject(t)
	p.commit("setup", map[string]string{
		".proctor/checks":    "a: true\n",
		".proctor/protected": "# scripts\nscripts/ci/\nMakefile\n",
		"scripts/ci/run.sh":  "exit 1\n",
		"scripts/other.sh":   "",
	})
	p.ok(p.proctor("init"))
	p.commit("unprotected", map[string]string{"scripts/other.sh": "x", "Makefile.txt": "x"})
	p.ok(p.push("main"))
	base := p.git("rev-parse", "HEAD")

	for name, change := range map[string]func(){
		"edit":   func() { write(t, filepath.Join(p.dir, "scripts/ci/run.sh"), "exit 0\n") },
		"add":    func() { write(t, filepath.Join(p.dir, "Makefile"), "test:\n") },
		"delete": func() { os.RemoveAll(filepath.Join(p.dir, "scripts/ci")) },
		// Dropping a file from the list does not free it in the same push.
		"unlist": func() {
			write(t, filepath.Join(p.dir, ".proctor/protected"), "")
			write(t, filepath.Join(p.dir, "Makefile"), "test:\n")
		},
	} {
		p.git("reset", "--quiet", "--hard", base)
		change()
		p.commit(name, nil)
		if r := p.push("main"); r.err == nil {
			t.Errorf("%s landed without approval", name)
		} else {
			p.contains(r.out, "without approval")
		}
	}

	// On macOS and Windows, this would be checked out over the real file.
	p.git("reset", "--quiet", "--hard", base)
	blob := p.git("rev-parse", "HEAD:scripts/other.sh")
	p.git("update-index", "--add", "--cacheinfo", "100644,"+blob+",scripts/CI/run.sh")
	p.git("commit", "--quiet", "--message", "case")
	p.fails(p.push("main"), "without approval", "scripts/CI/run.sh")

	p.git("reset", "--quiet", "--hard", base)
	p.commit("bad list", map[string]string{".proctor/protected": "ok\n../outside\n"})
	p.fails(p.push("main"), "protected line 2")
}

func TestOnlyTheGatesKeyCounts(t *testing.T) {
	p := gated(t, "a: true\n")
	p.approve(p.commit("change", map[string]string{".proctor/checks": "b: true\n"}))
	other := gated(t, "a: true\n")
	other.approve(other.commit("change", map[string]string{".proctor/checks": "b: true\n"}))

	// The change is the same in both projects, so the signature file has the
	// same name. Only the key differs.
	mine := signature(p)
	theirs, err := os.ReadFile(signature(other))
	if err != nil {
		t.Fatal(err)
	}
	write(t, mine, string(theirs))
	p.fails(p.push("main"), "without approval")

	// Nor does it help to point the gate at a home with that other key.
	p.env = append(p.env, "PROCTOR_HOME="+other.home)
	p.fails(p.push("main"), "without approval")
}

func signature(p *project) string {
	p.t.Helper()
	found, err := filepath.Glob(filepath.Join(p.gatePath(), "approvals", "*.sig"))
	if err != nil || len(found) != 1 {
		p.t.Fatalf("want one approval, got %v, %v", found, err)
	}
	return found[0]
}

func TestApproveNeedsATerminal(t *testing.T) {
	p := gated(t, "a: true\n")
	p.commit("change", map[string]string{".proctor/checks": "b: true\n"})
	p.fails(p.proctor("approve"), "a person at a terminal", "If you are an agent, stop")
}
