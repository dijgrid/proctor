package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const github = "https://github.com/me/demo.git"

// withGitHub gives a project a stand-in for its GitHub repository. Only the
// project's own git settings lead there, as with a GitHub account that is set
// up for one project.
func withGitHub(t *testing.T) (p *project, hub string) {
	t.Helper()
	p = newProject(t)
	p.commit("add checks", map[string]string{".proctor/checks": "a: test ! -e broken\n"})
	hub = filepath.Join(filepath.Dir(p.dir), "hub.git")
	p.ok(p.run("git", "init", "--quiet", "--bare", "--initial-branch=main", hub))
	p.git("remote", "add", "origin", github)
	p.git("config", "--local", "url."+filepath.ToSlash(hub)+".insteadOf", github)
	p.git("push", "--quiet", "origin", "main")
	return p, hub
}

func (p *project) refIn(repo, ref string) string {
	return strings.TrimSpace(p.run("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref).out)
}

func TestMirror(t *testing.T) {
	p, hub := withGitHub(t)
	p.contains(p.ok(p.proctor("init")), "copied to github.com/me/demo", "git remote set-url --push origin")

	// Pushed from a clone, whose commits the project itself has never seen.
	project := p.dir
	p.ok(p.run("git", "clone", "--quiet", p.gatePath(), "../clone"))
	p.dir = filepath.Join(filepath.Dir(p.dir), "clone")
	head := p.commit("from a clone", map[string]string{"new": ""})
	p.git("tag", "v1")
	p.contains(p.ok(p.run("git", "push", "origin", "main", "v1", "main:feature")), "Copied main to github.com/me/demo")
	if got := p.refIn(hub, "refs/heads/main"); got != head {
		t.Errorf("GitHub has %q; want %q", got, head)
	}
	if p.refIn(hub, "refs/notes/proctor") == "" {
		t.Error("the results were not copied")
	}
	if p.refIn(hub, "refs/heads/feature")+p.refIn(hub, "refs/tags/v1") != "" {
		t.Error("copied more than main and the results")
	}

	// A refused push copies nothing.
	p.commit("broken", map[string]string{"broken": ""})
	p.fails(p.run("git", "push", "origin", "main"), "Push refused")
	if got := p.refIn(hub, "refs/heads/main"); got != head {
		t.Error("a refused push reached GitHub")
	}

	// A new gate continues the record.
	notes := p.refIn(hub, "refs/notes/proctor")
	p.dir = project
	p.env = append(p.env, "PROCTOR_HOME="+p.home+"2")
	p.home += "2"
	p.git("remote", "remove", "gate")
	p.git("fetch", "--quiet", "origin")
	p.git("merge", "--quiet", "--ff-only", "origin/main")
	p.ok(p.proctor("init"))
	if got := p.gateRef("refs/notes/proctor"); got != notes {
		t.Errorf("the new gate's results are at %q; want %q", got, notes)
	}
}

func TestMirrorCatchesUp(t *testing.T) {
	p, hub := withGitHub(t)
	p.ok(p.proctor("init"))
	away := hub + ".away"
	if err := os.Rename(hub, away); err != nil {
		t.Fatal(err)
	}
	p.commit("offline 1", map[string]string{"one": ""})
	p.contains(p.ok(p.push("main")), "Landing", "could not copy it to github.com/me/demo", "Nothing is lost", "proctor mirror")
	head := p.commit("offline 2", map[string]string{"two": ""})
	p.ok(p.push("main"))
	p.fails(p.proctor("mirror"), "Could not copy main")

	if err := os.Rename(away, hub); err != nil {
		t.Fatal(err)
	}
	// Any push to the gate will do.
	p.contains(p.ok(p.push("main:feature")), "Copied main")
	if got := p.refIn(hub, "refs/heads/main"); got != head {
		t.Errorf("GitHub has %q; want %q", got, head)
	}
	if out := p.ok(p.push("main:feature2")); strings.Contains(out, "Copied") {
		t.Errorf("copied again with nothing to copy:\n%s", out)
	}
	p.contains(p.ok(p.proctor("mirror")), "Up to date")
}

func TestMirrorNeverOverwrites(t *testing.T) {
	p, hub := withGitHub(t)
	p.ok(p.proctor("init"))
	base := p.git("rev-parse", "HEAD")
	theirs := p.commit("made on GitHub", map[string]string{"theirs": ""})
	p.git("push", "--quiet", "origin", "main")
	p.git("reset", "--quiet", "--hard", base)
	p.commit("made here", map[string]string{"ours": ""})
	p.contains(p.ok(p.push("main")), "Landing", "commits that are not in the gate", "Nothing there was overwritten")
	if got := p.refIn(hub, "refs/heads/main"); got != theirs {
		t.Error("GitHub was overwritten")
	}

	p.git("fetch", "--quiet", "origin")
	p.git("merge", "--quiet", "--no-edit", "origin/main")
	p.contains(p.ok(p.push("main")), "Copied main")
}

func TestMirrorSetting(t *testing.T) {
	p, hub := withGitHub(t)
	p.contains(p.ok(p.proctor("init", "--mirror", "off")), "Nothing is copied to GitHub")
	p.contains(p.ok(p.proctor("init")), "Nothing is copied to GitHub") // Still off.
	p.fails(p.proctor("mirror"), "no mirror")
	p.fails(p.proctor("init", "--mirror", "nonsense"), "no remote called")
	p.contains(p.ok(p.proctor("init", "--mirror", hub)), "Accepted work will be copied")

	if err := os.Rename(hub, hub+".away"); err != nil {
		t.Fatal(err)
	}
	p.contains(p.ok(p.proctor("init", "--mirror", "origin")), "does not work yet")
}

func TestStatusKnowsWhatTheMirrorHas(t *testing.T) {
	const behind = "does not have the latest main yet"
	p, hub := withGitHub(t)
	p.ok(p.proctor("init"))
	if out := p.ok(p.proctor("status")); strings.Contains(out, behind) {
		t.Errorf("GitHub has everything right after setup, but:\n%s", out)
	}

	// Another mirror starts from what it has itself.
	empty := hub + ".empty"
	p.git("init", "--quiet", "--bare", "--initial-branch=main", empty)
	p.ok(p.proctor("init", "--mirror", empty))
	p.contains(p.ok(p.proctor("status")), behind)
	p.ok(p.proctor("mirror"))
	if out := p.ok(p.proctor("status")); strings.Contains(out, behind) {
		t.Errorf("the mirror has caught up, but:\n%s", out)
	}

	// Work that landed before setup but never reached GitHub still counts.
	p, _ = withGitHub(t)
	p.commit("not on GitHub yet", map[string]string{"new": ""})
	p.ok(p.proctor("init"))
	p.contains(p.ok(p.proctor("status")), behind)
}
