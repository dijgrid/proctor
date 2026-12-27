// Package mirror copies accepted work from the gate to GitHub.
//
// It pushes with the git settings of the project that the gate was made for.
// Those decide which GitHub account and credential is used, which can differ
// from project to project, and Proctor has no credential of its own to keep.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
	"github.com/dijgrid/proctor/internal/record"
)

const (
	// Off is stored instead of an address when the person wants no mirror.
	Off = "off"

	configKey = app.Product + ".mirror"
	branch    = "refs/heads/" + app.Branch
	// sentRef remembers the main that the mirror has.
	sentRef = "refs/" + app.Product + "/mirrored"
)

// Mirror is where a gate's accepted work is copied to.
type Mirror struct {
	gate   git.Repo
	source string // The git directory of the project.
	url    string
}

// Of returns a gate's mirror, or nil if it has none.
func Of(ctx context.Context, gate git.Repo, source string) (*Mirror, error) {
	url, err := Setting(ctx, gate)
	if err != nil || url == "" || url == Off {
		return nil, err
	}
	return &Mirror{gate, source, url}, nil
}

// Setting returns the stored address, Off, or "" if nothing was decided yet.
func Setting(ctx context.Context, gate git.Repo) (string, error) {
	return gate.Config(ctx, "--local", "--get", configKey)
}

// Set stores an address or Off.
func Set(ctx context.Context, gate git.Repo, url string) error {
	_, err := gate.Run(ctx, "config", "--local", configKey, url)
	return err
}

var addressRE = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9+.-]*://)?(?:[^@/]*@)?([^/:]+)(?::\d+/|[:/])(.*?)(?:\.git)?/?$`)

// Display is a short form of an address, without any credential in it.
func Display(url string) string {
	if m := addressRE.FindStringSubmatch(url); m != nil && len(m[1]) > 1 { // One letter is a Windows drive.
		return m[1] + "/" + strings.TrimPrefix(m[2], "/")
	}
	return url
}

// IsGitHub reports whether an address looks like GitHub. SSH setups with
// several accounts use host names such as "github-work".
func IsGitHub(url string) bool {
	m := addressRE.FindStringSubmatch(url)
	return m != nil && strings.Contains(strings.ToLower(m[1]), "github")
}

func (m *Mirror) String() string { return Display(m.url) }

// Pending returns the commit that the mirror still needs, or "" if it has
// everything.
func (m *Mirror) Pending(ctx context.Context) (string, error) {
	current, err := m.gate.Commit(ctx, branch)
	if err != nil {
		return "", err
	}
	sent, err := m.gate.Commit(ctx, sentRef)
	if err != nil || sent == current {
		return "", err
	}
	return current, nil
}

// ErrDiverged means that the mirror's main has commits that the gate lacks.
var ErrDiverged = errors.New("its " + app.Branch + " has commits that are not in the gate")

// Push sends main and the results. It never overwrites anything.
func (m *Mirror) Push(ctx context.Context) error {
	commit, err := m.gate.Commit(ctx, branch)
	if err != nil || commit == "" {
		return err
	}
	refs := []string{commit + ":" + branch}
	notes, err := m.gate.Run(ctx, "for-each-ref", "--format=%(objectname)", record.NotesRef)
	if err != nil {
		return err
	}
	if notes != "" {
		refs = append(refs, notes+":"+record.NotesRef)
	}
	if err := m.pushLFS(ctx, commit); err != nil {
		return err
	}
	if err := m.push(ctx, append([]string{"--atomic"}, refs...)...); err != nil {
		// Another push may have sent this commit and more in the meantime.
		if pending, pendingErr := m.Pending(ctx); pendingErr == nil && pending == "" {
			return nil
		}
		return err
	}
	_, err = m.gate.Run(ctx, "update-ref", sentRef, commit)
	return err
}

// pushLFS sends the content of Git LFS files, which has to be there before the
// commits that need it. Git does this in a hook, but push keeps hooks out.
func (m *Mirror) pushLFS(ctx context.Context, commit string) error {
	uses, err := m.gate.UsesLFS(ctx, commit)
	if err != nil || !uses {
		return err
	}
	sent, err := m.gate.Commit(ctx, sentRef)
	if err != nil {
		return err
	}
	if sent == "" {
		sent = git.ZeroOID
	}
	repo := m.project(ctx)
	address, err := repo.Run(ctx, "ls-remote", "--get-url", m.url) // This applies the project's insteadOf.
	if err != nil {
		return err
	}
	storage := []string{"-c", "lfs.storage=" + filepath.ToSlash(git.LFSStorage(m.gate.Dir))}
	if local := git.LFSAddress(address); local != address {
		// The setting would apply to the receiving side too. Another directory
		// needs no sign-in, so the gate can send the files itself.
		repo, address, storage = m.gate, local, nil
	}
	repo.Input = fmt.Sprintf("%[1]s %[2]s %[1]s %[3]s\n", branch, commit, sent)
	_, err = repo.Run(ctx, append(storage, "lfs", "pre-push", address, address)...)
	return m.explain(err)
}

// Test finds out whether a push would be accepted, without sending anything. It
// also looks up which main the mirror has, since work can get there without the
// gate, and the address may be new.
func (m *Mirror) Test(ctx context.Context) error {
	commit, err := m.gate.Commit(ctx, branch)
	if err != nil || commit == "" {
		return err
	}
	if err := m.push(ctx, "--dry-run", commit+":"+branch); err != nil {
		return err
	}
	line, err := m.project(ctx).Run(ctx, "ls-remote", m.url, branch)
	if err != nil {
		return m.explain(err)
	}
	theirs, _, _ := strings.Cut(line, "\t")
	if theirs != "" {
		// The dry run was accepted, so what is there is part of the gate's main.
		_, err = m.gate.Run(ctx, "update-ref", sentRef, theirs)
	} else {
		_, err = m.gate.Run(ctx, "update-ref", "-d", sentRef)
	}
	return err
}

// Adopt copies results that the mirror already has into a gate without any,
// so that a new gate continues the record of an earlier one.
func (m *Mirror) Adopt(ctx context.Context) error {
	refspec := "+" + record.NotesPattern + ":" + record.NotesPattern
	if _, err := m.project(ctx).Run(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", m.url, refspec); err != nil {
		return m.explain(err)
	}
	_, err := m.gate.Run(ctx, "fetch", "--quiet", "--no-tags", filepath.ToSlash(m.source), refspec)
	return err
}

func (m *Mirror) push(ctx context.Context, args ...string) error {
	if _, err := os.Stat(m.source); err != nil {
		return fmt.Errorf("the project is no longer at %s. Run \"%s init\" where it is now", m.source, app.Command)
	}
	// The options undo settings that would send more than this, or run the
	// project's own hooks.
	options := []string{"push", "--porcelain", "--no-verify", "--no-follow-tags", "--recurse-submodules=no"}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		i++
	}
	full := append(append(append(options, args[:i]...), m.url), args[i:]...)
	_, err := m.project(ctx).Run(ctx, full...)
	return m.explain(err)
}

// project runs git with the project's settings and the gate's commits.
func (m *Mirror) project(ctx context.Context) git.Repo {
	repo := git.Repo{Dir: m.source, Env: append(git.CleanEnv(),
		"GIT_DIR="+m.source,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(m.gate.Dir, "objects"),
		"LC_ALL=C",
		// Fail and say so. Nobody may be there to answer a question.
		"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never",
	)}
	ssh := os.Getenv("GIT_SSH_COMMAND")
	if ssh == "" {
		ssh, _ = repo.Config(ctx, "--get", "core.sshCommand")
	}
	if ssh == "" && os.Getenv("GIT_SSH") == "" {
		ssh = "ssh"
	}
	if ssh != "" && !strings.Contains(strings.ToLower(ssh), "plink") { // PuTTY has other options.
		repo.Env = append(repo.Env, "GIT_SSH_COMMAND="+ssh+" -o BatchMode=yes -o ConnectTimeout=15")
	}
	return repo
}

// explain shortens git's message to the part that matters.
func (m *Mirror) explain(err error) error {
	var gitErr *git.Error
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("it took too long to answer")
	}
	if !errors.As(err, &gitErr) {
		return err
	}
	if strings.Contains(gitErr.Stdout, "[rejected]") {
		return ErrDiverged
	}
	var lines []string
	for _, line := range strings.Split(gitErr.Stderr, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "remote:"))
		if line == "" || strings.HasPrefix(line, "hint:") || strings.HasPrefix(line, "To ") {
			continue
		}
		lines = append(lines, line)
	}
	text := strings.Join(lines[:min(3, len(lines))], " ")
	if text == "" {
		text = gitErr.Error()
	}
	return errors.New(strings.ReplaceAll(text, m.url, m.String()))
}

// Timeout is how long a push to the gate waits for the mirror.
const Timeout = 2 * time.Minute
