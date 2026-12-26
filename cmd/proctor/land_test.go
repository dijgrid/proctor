package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitUntil fails the test if something takes too long to become true.
func (p *project) waitUntil(what string, ok func() bool) {
	p.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("waited too long until %s", what)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestLandMergesTheLatestMain(t *testing.T) {
	p := gated(t, "both: ls; test -e a && test -e b\n")
	p.git("switch", "--quiet", "--create", "feature")
	feature := p.commit("add a", map[string]string{"a": ""})
	p.fails(p.proctor("land"), "both failed", "Push refused", "goes on if you are cut off")
	p.contains(p.ok(p.proctor("status")), "was refused, just now: both failed with exit code 1", "add a", "Full output: ")

	p.git("switch", "--quiet", "main")
	main := p.commit("add b", map[string]string{"b": "", ".proctor/checks": "b: test -e b\n"})
	p.approve(main)
	p.ok(p.push("main"))
	p.git("config", "user.email", "me@example.com")
	out := p.ok(p.proctor("land", "feature"))
	p.contains(out, "merged with main", "✅ 1 check passed", "feature is on main", "git merge gate/main")
	if strings.Contains(out, "remote:") || strings.Contains(out, "HEAD -> main") {
		t.Errorf("shows git's own output:\n%s", out)
	}
	p.git("fetch", "--quiet", "gate")
	if got := p.git("log", "-1", "--format=%s|%ae|%P", "gate/main"); got != "Merge branch 'feature'|me@example.com|"+main+" "+feature {
		t.Errorf("the merge is %q", got)
	}
	p.contains(p.ok(p.proctor("status")), "was accepted, just now")
	p.contains(p.ok(p.proctor("land", "feature")), "already on main")
}

func TestLandStopsForConflictsAndApproval(t *testing.T) {
	p := gated(t, "ok: true\n")
	p.git("switch", "--quiet", "--create", "feature")
	p.commit("feature", map[string]string{"file.txt": "feature\n"})
	p.git("switch", "--quiet", "--create", "checks", "main")
	checks := p.commit("weaken", map[string]string{".proctor/checks": "other: true\n"})
	p.git("switch", "--quiet", "main")
	p.commit("main", map[string]string{"file.txt": "main\n"})
	p.ok(p.push("main"))
	p.fails(p.proctor("land", "feature"), "conflicts with main", "file.txt")
	p.contains(p.ok(p.proctor("status")), "feature did not land", "Full output: ")
	p.fails(p.proctor("land", "checks"), "needs approval", "proctor approve checks")
	p.approve(p.git("commit-tree", "-p", "main", "-p", checks, "-m", "merge", p.git("merge-tree", "--write-tree", "main", checks)))
	p.contains(p.ok(p.proctor("land", "checks")), "with approval", "checks is on main")
}

func TestLandSurvivesItsCommand(t *testing.T) {
	p := newProject(t)
	started, finish := filepath.Join(p.home, "started"), filepath.Join(p.home, "finish")
	p.commit("add checks", map[string]string{".proctor/checks": "slow: touch \"$PROCTOR_HOME/started\"; while ! test -e \"$PROCTOR_HOME/finish\"; do sleep 0.1; done\n"})
	p.ok(p.proctor("init"))
	head := p.commit("second", map[string]string{"file.txt": "two\n"})

	cmd := exec.Command(binary, "land")
	cmd.Dir, cmd.Env = p.dir, p.env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the check runs", func() bool { return exists(started) })
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	p.contains(p.ok(p.proctor("status")), "Landing main for", "proctor status --wait")

	time.AfterFunc(time.Second, func() { write(t, finish, "") })
	// Asking for the same landing again joins it.
	p.contains(p.ok(p.proctor("land")), "Already landing main", "main is on main")
	p.contains(p.ok(p.proctor("status", "--wait")), "main is on main")
	if got := p.gateRef("refs/heads/main"); got != head {
		t.Errorf("the gate's main is %q; want %q", got, head)
	}
	if runs, _ := filepath.Glob(filepath.Join(p.gatePath(), "runs", "*")); len(runs) != 1 {
		t.Errorf("want one run, got %v", runs)
	}
}

func TestLandCanBeStopped(t *testing.T) {
	p := newProject(t)
	tmp := t.TempDir()
	p.env = append(p.env, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	p.commit("add checks", map[string]string{".proctor/checks": "hang: touch \"$PROCTOR_HOME/started\"; sleep 60\n"})
	p.ok(p.proctor("init"))
	first := p.gateRef("refs/heads/main")
	p.commit("second", map[string]string{"file.txt": "two\n"})
	done := make(chan result)
	go func() { done <- p.proctor("land") }()
	p.waitUntil("the check runs", func() bool { return exists(filepath.Join(p.home, "started")) })
	p.contains(p.ok(p.proctor("land", "--stop")), "Stopped landing main")
	if r := <-done; r.err == nil {
		t.Errorf("a stopped landing succeeded:\n%s", r.out)
	}
	p.fails(p.proctor("land", "--stop"), "not being landed")
	if got := p.gateRef("refs/heads/main"); got != first {
		t.Error("main changed")
	}
	p.waitUntil("the checkouts are gone", func() bool {
		left, _ := filepath.Glob(filepath.Join(tmp, "proctor-*"))
		return len(left) == 0
	})
}

func TestLandPullRequest(t *testing.T) {
	p, hub := withGitHub(t)
	p.ok(p.proctor("init"))
	p.git("switch", "--quiet", "--create", "theirs")
	head := p.commit("their work", map[string]string{"theirs": ""})
	p.git("push", "--quiet", "origin", "HEAD:refs/pull/7/head")
	p.git("switch", "--quiet", "main")
	p.git("branch", "-D", "theirs")
	p.commit("our work", map[string]string{"ours": ""})
	p.ok(p.push("main"))

	p.contains(p.ok(p.proctor("check", "7")), "merged with main", "proctor land 7")
	p.contains(p.ok(p.proctor("land", "#7")), "Copied main to github.com/me/demo", "pull request 7 is on main")
	if got := p.refIn(hub, "refs/heads/main^2"); got != head {
		t.Errorf("GitHub's main has %q as the merged commit; want %q", got, head)
	}
	p.contains(p.ok(p.run("git", "-C", hub, "log", "-1", "--format=%s", "main")), "Merge pull request #7")
	p.fails(p.proctor("land", "8"), "no branch or pull request 8")
}
