package main

// These tests drive the real command and real pushes, because what matters is
// how git, the hook and the shell behave together on each system.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dijgrid/proctor/internal/approval"
	"github.com/dijgrid/proctor/internal/git"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "proctor-test-")
	if err != nil {
		panic(err)
	}
	// A space and a quote in the path make sure that the hook copes with both.
	binary = filepath.Join(dir, "it's a dir", "proctor")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type project struct {
	t    *testing.T
	dir  string
	home string
	env  []string
}

// newProject makes a repository with one commit, and no gate.
func newProject(t *testing.T) *project {
	t.Helper()
	root := t.TempDir()
	p := &project{t: t, dir: filepath.Join(root, "demo"), home: filepath.Join(root, "home dir")}
	config := filepath.Join(root, "gitconfig")
	write(t, config, "[user]\n\tname = Test\n\temail = test@example.com\n[core]\n\tautocrlf = false\n")
	p.env = append(os.Environ(), "PROCTOR_HOME="+p.home, "GIT_CONFIG_GLOBAL="+config, "GIT_CONFIG_NOSYSTEM=1", "NO_COLOR=1")
	if err := os.Mkdir(p.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p.git("init", "--quiet", "--initial-branch=main")
	p.commit("first", map[string]string{"file.txt": "one\n"})
	return p
}

// gated makes a project with a gate and a landed check file.
func gated(t *testing.T, checks string) *project {
	t.Helper()
	p := newProject(t)
	p.commit("add checks", map[string]string{".proctor/checks": checks})
	p.ok(p.proctor("init"))
	return p
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

type result struct {
	out string
	err error
}

func (p *project) run(name string, args ...string) result {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = p.dir, p.env
	out, err := cmd.CombinedOutput()
	return result{string(out), err}
}

func (p *project) proctor(args ...string) result { return p.run(binary, args...) }

func (p *project) git(args ...string) string {
	p.t.Helper()
	return strings.TrimSpace(p.ok(p.run("git", args...)))
}

func (p *project) push(args ...string) result {
	return p.run("git", append([]string{"push", "gate"}, args...)...)
}

func (p *project) commit(message string, files map[string]string) string {
	p.t.Helper()
	for name, text := range files {
		write(p.t, filepath.Join(p.dir, filepath.FromSlash(name)), text)
	}
	p.git("add", "--all")
	p.git("commit", "--quiet", "--message", message)
	return p.git("rev-parse", "HEAD")
}

func (p *project) gatePath() string { return filepath.Join(p.home, "gates", "demo.git") }

// gateRef returns the commit a ref has in the gate, or "".
func (p *project) gateRef(ref string) string {
	r := p.run("git", "-C", p.gatePath(), "rev-parse", "--verify", "--quiet", ref)
	return strings.TrimSpace(r.out)
}

func (p *project) ok(r result) string {
	p.t.Helper()
	if r.err != nil {
		p.t.Fatalf("unexpected failure: %v\n%s", r.err, r.out)
	}
	return r.out
}

func (p *project) fails(r result, want ...string) {
	p.t.Helper()
	if r.err == nil {
		p.t.Fatalf("unexpected success:\n%s", r.out)
	}
	p.contains(r.out, want...)
}

func (p *project) contains(out string, want ...string) {
	p.t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			p.t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

// approve signs off on a commit as the person would, but with a key that has no
// passphrase, because the tests have no terminal to type one in.
func (p *project) approve(commit string) {
	p.t.Helper()
	ctx := context.Background()
	key := approval.KeyIn(p.home)
	if exists, err := key.Exists(); err != nil {
		p.t.Fatal(err)
	} else if !exists {
		tool, err := git.Tool(ctx, "ssh-keygen")
		if err != nil {
			p.t.Fatal(err)
		}
		p.ok(p.run(tool, "-q", "-t", "ed25519", "-N", "", "-f", key.Path()))
	}
	if ok, err := key.Enroll(p.gatePath()); err != nil || !ok {
		p.t.Fatalf("cannot enroll the key: %v", err)
	}
	change, err := approval.Compare(ctx, git.At(p.dir), "demo", p.gateRef("refs/heads/main"), commit)
	if err != nil || change == nil {
		p.t.Fatalf("nothing to approve: %v", err)
	}
	signature, err := key.Sign(ctx, change)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := change.Save(ctx, p.gatePath(), signature); err != nil {
		p.t.Fatal(err)
	}
}

func TestInit(t *testing.T) {
	p := newProject(t)
	head := p.git("rev-parse", "HEAD")
	p.git("remote", "add", "origin", "https://example.com/demo.git")
	out := p.ok(p.proctor("init"))
	p.contains(out, "Created the gate", "Its history was not checked", "Wrote .proctor/checks", `remote "origin" is unchanged`)
	if got := p.gateRef("refs/heads/main"); got != head {
		t.Errorf("the gate's main is %q; want %q", got, head)
	}

	// Again, from a subdirectory and then from a linked worktree.
	p.contains(p.ok(p.proctor("init")), "Refreshed the gate")
	p.git("worktree", "add", "--quiet", "../linked", "-b", "linked")
	p.dir = filepath.Join(filepath.Dir(p.dir), "linked")
	p.contains(p.ok(p.proctor("init")), "Refreshed the gate")
}

func TestInitRefusesAnotherProjectsGate(t *testing.T) {
	p := newProject(t)
	p.ok(p.proctor("init"))
	other := newProject(t)
	other.env = append(other.env, "PROCTOR_HOME="+p.home)
	other.fails(other.proctor("init"), `already a gate called "demo"`, "init --name")
	other.ok(other.proctor("init", "--name", "demo2"))
}

// fakePlanFS puts a planfs command first on the PATH.
func (p *project) fakePlanFS(script string) {
	p.t.Helper()
	dir := p.t.TempDir()
	path := filepath.Join(dir, "planfs")
	write(p.t, path, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		p.t.Fatal(err)
	}
	p.env = append(p.env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestPlanFSCheck(t *testing.T) {
	p := newProject(t)
	before := p.git("rev-parse", "HEAD")
	write(t, filepath.Join(p.dir, ".planfs", "tasks", "one.md"), "")
	p.fakePlanFS(`echo "args: $*"; test "$3" = HEAD..HEAD`)
	if out := p.ok(p.proctor("init")); strings.Contains(out, "1.6.0 or later") {
		t.Errorf("complained about a PlanFS that has the command:\n%s", out)
	}
	head := p.commit("no task", nil)
	p.approve(head)
	p.fails(p.push("main"), "❌ planfs", "args: git validate-commits "+before+".."+head)

	const upgrade = "npm install -g planfs-cli@latest"
	p.fakePlanFS(`echo 'Argument: action, Given: "validate-commits", Choices: "commit-message"'; exit 1`)
	p.fails(p.push("main"), "Your commits are not the problem", upgrade)
	p.fakePlanFS("exit 127")
	p.fails(p.push("main"), upgrade)

	write(t, filepath.Join(p.dir, ".proctor", "checks"), "test: true\n")
	p.contains(p.ok(p.proctor("init")), "every push to main is refused", upgrade)
}

func TestInitAddsPlanFS(t *testing.T) {
	p := newProject(t)
	p.fakePlanFS("exit 0")
	file := filepath.Join(p.dir, ".proctor", "checks")
	count := func() int {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(text), "\nplanfs: ")
	}
	p.ok(p.proctor("init"))
	if count() != 0 {
		t.Error("added PlanFS to a project that does not use it")
	}

	// A project that starts using PlanFS later gets the check by setting up
	// again, once, after the checks it already has.
	write(t, filepath.Join(p.dir, ".planfs", "tasks", "one.md"), "")
	write(t, file, "test: true")
	p.contains(p.ok(p.proctor("init")), "Found .planfs")
	p.ok(p.proctor("init"))
	if count() != 1 {
		t.Errorf("found %d PlanFS checks; want 1", count())
	}

	write(t, file, "test: true\n# planfs: off\n")
	p.ok(p.proctor("init"))
	if count() != 0 {
		t.Error("brought back a check that was turned off")
	}
}

func TestMissingCommandIsExplained(t *testing.T) {
	p := gated(t, "lint: no-such-command-here\n")
	p.fails(p.proctor("check"), "exit code 127", "A command was not found")
}

func TestInitCleansUpTheDirectoryName(t *testing.T) {
	p := newProject(t)
	spaced := filepath.Join(filepath.Dir(p.dir), "My demo (2)")
	if err := os.Rename(p.dir, spaced); err != nil {
		t.Fatal(err)
	}
	p.dir = spaced
	p.contains(p.ok(p.proctor("init")), "My-demo-2.git")
	p.contains(p.ok(p.proctor("init")), "Refreshed the gate")
	p.fails(p.proctor("init", "--name", "my demo"), "cannot be used as a gate name")
}

func TestInitNeedsMain(t *testing.T) {
	p := newProject(t)
	p.git("branch", "-m", "master")
	p.fails(p.proctor("init"), "no local main branch")
}

func TestPassingPushLands(t *testing.T) {
	p := gated(t, "one: grep -q two file.txt\ntwo: echo hello | grep hello\n")
	head := p.commit("second", map[string]string{"file.txt": "two\n"})
	p.contains(p.ok(p.push("main")), "✅ one", "✅ two", "2 checks passed")
	if got := p.gateRef("refs/heads/main"); got != head {
		t.Errorf("the gate's main is %q; want %q", got, head)
	}
}

func TestFailingPushIsRefused(t *testing.T) {
	p := gated(t, "good: true\nbad: echo the reason; exit 7\nlater: true\n")
	before := p.gateRef("refs/heads/main")
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.fails(p.push("--no-verify", "main"), "✅ good", "❌ bad", "exit code 7", "the reason", "not run", "main has not changed", "proctor check")
	if got := p.gateRef("refs/heads/main"); got != before {
		t.Error("main moved")
	}
}

func TestChecksSeeOnlyThePushedCommit(t *testing.T) {
	p := gated(t, "clean: test ! -e untracked && test -z \"$(git status --porcelain)\"\nfile: grep -q two file.txt\n")
	p.commit("second", map[string]string{"file.txt": "two\n"})
	write(t, filepath.Join(p.dir, "untracked"), "x")
	write(t, filepath.Join(p.dir, "file.txt"), "changed\n")
	p.contains(p.ok(p.proctor("check")), "2 uncommitted files")
	p.ok(p.push("main"))
}

func TestCommandFailsIfAnyPartFails(t *testing.T) {
	p := gated(t, "both: false; true\n")
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.fails(p.push("main"), "❌ both")
}

func TestFirstPushToAnEmptyGate(t *testing.T) {
	p := newProject(t)
	p.git("update-ref", "-d", "HEAD")
	p.ok(p.proctor("init"))
	p.approve(p.commit("first", nil))
	p.fails(p.push("main"), "has no checks in it")
	p.approve(p.commit("checks", map[string]string{".proctor/checks": "n: test $(git rev-list --count $PROCTOR_COMMITS) = 2\n"}))
	p.ok(p.proctor("check"))
	p.ok(p.push("main"))
}

func TestMissingChecksFile(t *testing.T) {
	p := gated(t, "ok: true\n")
	p.git("rm", "--quiet", ".proctor/checks")
	p.approve(p.commit("drop checks", nil))
	p.fails(p.push("main"), "There is no .proctor/checks")
}

func TestHistoryIsProtected(t *testing.T) {
	p := gated(t, "ok: true\n")
	before := p.gateRef("refs/heads/main")
	p.fails(p.push(":main"), "cannot be deleted")
	p.git("commit", "--quiet", "--amend", "--message", "rewritten")
	p.fails(p.push("--force", "main"), "would drop commits", "git pull --no-rebase")
	p.fails(p.push("main:refs/heads/Main"), "too close to")
	p.fails(p.push("main:refs/notes/x"), "only takes branches and tags")
	// One bad ref refuses the whole push.
	p.fails(p.push("--force", "main:feature", "main:main"), "would drop commits")
	if p.gateRef("refs/heads/feature") != "" {
		t.Error("part of a refused push landed")
	}
	if got := p.gateRef("refs/heads/main"); got != before {
		t.Error("main moved")
	}
}

func TestPersonalHooksPathDoesNotDisableTheGate(t *testing.T) {
	p := gated(t, "bad: false\n")
	p.git("config", "--global", "core.hooksPath", filepath.ToSlash(t.TempDir()))
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.fails(p.push("main"), "❌ bad")
	p.fails(p.run("git", "-c", "core.hooksPath=/nowhere", "push", "gate", "main"), "❌ bad")
}

func TestMissingProgramRefusesPushes(t *testing.T) {
	p := gated(t, "ok: true\n")
	hook := filepath.Join(p.gatePath(), "hooks", "pre-receive")
	text, err := os.ReadFile(hook)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hook, strings.Replace(string(text), "/proctor", "/gone", 1))
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.fails(p.push("main"), "The gate cannot find", "proctor init")
}

func TestFeatureBranch(t *testing.T) {
	p := gated(t, "both: test -e a && test -e b\n")
	p.git("switch", "--quiet", "--create", "feature")
	p.commit("add a", map[string]string{"a": ""})
	p.contains(p.ok(p.push("feature")), "Storing feature without checking it")
	p.fails(p.proctor("check"), "❌ both")

	// main gets the other half, so only the merge of both passes.
	p.git("switch", "--quiet", "main")
	p.approve(p.commit("add b", map[string]string{"b": "", ".proctor/checks": "both: test -e b\n"}))
	p.ok(p.push("main"))
	p.contains(p.ok(p.proctor("check", "feature")), "merged with main", "1 check passed", "proctor land feature")

	// A clone has the gate as origin, and the branch only as a remote branch.
	p.ok(p.run("git", "clone", "--quiet", p.gatePath(), "../clone"))
	p.dir = filepath.Join(filepath.Dir(p.dir), "clone")
	p.contains(p.ok(p.proctor("check", "feature")), "origin/feature", "merged with main")
	p.fails(p.proctor("check", "nonsense"), `called "nonsense"`)
}

func TestCheckReportsConflicts(t *testing.T) {
	p := gated(t, "ok: true\n")
	p.git("switch", "--quiet", "--create", "feature")
	p.commit("feature", map[string]string{"file.txt": "feature\n"})
	p.git("switch", "--quiet", "main")
	p.commit("main", map[string]string{"file.txt": "main\n"})
	p.ok(p.push("main"))
	p.fails(p.proctor("check", "feature"), "conflicts with main", "file.txt")
}

func TestChecksAreToldTheCommits(t *testing.T) {
	// Only commits that would land are listed, in the gate and in check alike.
	p := gated(t, "commits: git log --format=%s $PROCTOR_COMMITS; git cat-file -e $PROCTOR_BASE; false\n")
	p.git("switch", "--quiet", "--create", "feature")
	p.commit("subject A", map[string]string{"a": ""})
	p.commit("subject B", map[string]string{"b": ""})
	for _, r := range []result{p.proctor("check"), p.push("feature:main")} {
		p.fails(r, "│ subject A", "│ subject B")
		if strings.Contains(r.out, "add checks") {
			t.Errorf("listed a commit that was already on main:\n%s", r.out)
		}
	}
}

func TestChecksSeeLineEndingsAsCommitted(t *testing.T) {
	p := gated(t, "lf: test $(wc -c < unix.txt) = 4 && test $(wc -c < auto.txt) = 4\ncrlf: test $(wc -c < dos.txt) = 5\n")
	p.commit("files", map[string]string{
		".gitattributes": "auto.txt text=auto\ndos.txt text eol=crlf\n",
		"unix.txt":       "abc\n",
		"auto.txt":       "abc\n",
		"dos.txt":        "abc\n",
	})
	// This is what Git for Windows sets up by default.
	p.git("config", "--global", "core.autocrlf", "true")
	p.git("config", "--global", "core.eol", "crlf")
	p.ok(p.proctor("check"))
	p.ok(p.push("main"))
}

func TestLeftoverCheckoutIsReported(t *testing.T) {
	// Something that keeps the checkout from being deleted.
	check := "mkdir locked && touch locked/file && chmod 500 locked"
	if runtime.GOOS == "windows" {
		check = `powershell -NoProfile -Command "Start-Process -WindowStyle Hidden ping -ArgumentList '-n 8 127.0.0.1'"`
	} else if os.Geteuid() == 0 {
		t.Skip("root can delete everything")
	}
	p := gated(t, "leave: "+check+"\n")
	tmp, err := os.MkdirTemp("", "leftover-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = exec.Command("chmod", "-R", "u+w", tmp).Run()
		// On Windows, wait for the program that the check left running.
		for i := 0; os.RemoveAll(tmp) != nil; i++ {
			if i == 20 {
				t.Errorf("could not clean up %s", tmp)
				break
			}
			time.Sleep(time.Second)
		}
	}()
	p.env = append(p.env, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.contains(p.ok(p.proctor("check")), "1 check passed", "Could not delete the temporary checkout", "proctor-")
}

func TestCheckoutsAreCleanedUp(t *testing.T) {
	p := gated(t, "bad: false\n")
	tmp := t.TempDir()
	p.env = append(p.env, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	p.commit("second", map[string]string{"file.txt": "two\n"})
	p.fails(p.proctor("check"))
	p.fails(p.push("main"))
	left, err := filepath.Glob(filepath.Join(tmp, "proctor-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

func TestUsage(t *testing.T) {
	p := newProject(t)
	p.fails(p.proctor("frobnicate"), "unknown command")
	p.fails(p.proctor("check"), "no gate yet", "proctor init")
	for _, args := range [][]string{nil, {"check", "--help"}, {"init", "-h"}} {
		p.contains(p.ok(p.proctor(args...)), "check [branch]")
	}
}
