package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lfsFiles counts the Git LFS files whose content a repository has.
func (p *project) lfsFiles(gitDir string) (n int) {
	p.t.Helper()
	_ = filepath.WalkDir(filepath.Join(gitDir, "lfs", "objects"), func(_ string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			n++
		}
		return nil
	})
	return n
}

func TestLFS(t *testing.T) {
	p := newProject(t)
	if p.run("git", "lfs", "version").err != nil {
		t.Skip("git lfs is not installed")
	}
	p.git("lfs", "install", "--local")
	hub := filepath.Join(filepath.Dir(p.dir), "hub.git")
	p.git("init", "--quiet", "--bare", "--initial-branch=main", hub)
	p.commit("add a", map[string]string{
		".gitattributes":  "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		".proctor/checks": "real: ! grep -l git-lfs *.bin\n",
		"a.bin":           "content of a\n",
	})
	p.contains(p.ok(p.proctor("init", "--mirror", hub)), "Copied the project's Git LFS files")

	p.commit("add b", map[string]string{"b.bin": "content of b\n"})
	p.contains(p.ok(p.proctor("check")), "1 check passed")
	p.contains(p.ok(p.push("main")), "Landing", "Copied main")
	if gate, mirrored := p.lfsFiles(p.gatePath()), p.lfsFiles(hub); gate != 2 || mirrored != 2 {
		t.Errorf("the gate has %d files and the mirror %d; want 2 and 2", gate, mirrored)
	}

	// Work from a clone, whose files the project itself has never seen.
	project := p.dir
	p.git("clone", "--quiet", p.gatePath(), "../clone")
	p.dir = filepath.Join(filepath.Dir(p.dir), "clone")
	p.git("lfs", "install", "--local")
	p.git("lfs", "pull")
	p.git("checkout", "--quiet", "-b", "feature")
	p.commit("add c", map[string]string{"c.bin": "content of c\n"})
	p.git("push", "--quiet", "origin", "feature")
	p.dir = project
	p.contains(p.ok(p.proctor("check", "feature")), "1 check passed")

	// Without git lfs's own hook, a push leaves the content behind.
	p.commit("add d", map[string]string{"d.bin": "content of d\n"})
	r := p.run("git", "push", "--no-verify", "gate", "main")
	p.fails(r, "Git LFS file d.bin is missing", "git lfs push --all gate HEAD")
	if strings.Contains(r.out, "smudge") {
		t.Errorf("git's own message was not replaced:\n%s", r.out)
	}
	p.git("lfs", "push", "--all", "gate", "HEAD")
	p.ok(p.push("main"))
	if got := p.lfsFiles(hub); got != 3 {
		t.Errorf("the mirror has %d files; want 3", got)
	}

	// The branch from the clone lands, and so does a pull request whose file
	// only GitHub has.
	p.contains(p.ok(p.proctor("land", "feature")), "feature is on main")
	p.dir = filepath.Join(filepath.Dir(p.dir), "clone")
	p.commit("add e", map[string]string{"e.bin": "content of e\n"})
	p.git("remote", "add", "hub", hub)
	p.git("push", "--quiet", "hub", "HEAD:refs/pull/9/head")
	p.dir = project
	p.contains(p.ok(p.proctor("land", "9")), "pull request 9 is on main")
	if gate, mirrored := p.lfsFiles(p.gatePath()), p.lfsFiles(hub); gate != 5 || mirrored != 5 {
		t.Errorf("the gate has %d files and the mirror %d; want 5 and 5", gate, mirrored)
	}
}
