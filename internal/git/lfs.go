package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrNoLFS means that a project needs Git LFS and this computer lacks it.
var ErrNoLFS = errors.New("this project uses Git LFS, which is not installed")

// MissingLFSFile is returned when a checkout needs a Git LFS file whose content
// is in none of the object stores.
type MissingLFSFile struct{ Name string }

func (e *MissingLFSFile) Error() string {
	return "the content of the Git LFS file " + e.Name + " is missing"
}

// UsesLFS reports whether a commit has files in Git LFS. The answer is
// ErrNoLFS if it does and the git lfs command is missing.
func (r Repo) UsesLFS(ctx context.Context, commit string) (bool, error) {
	uses, err := r.Test(ctx, "grep", "--quiet", "--fixed-strings", "filter=lfs", commit, "--", ":(top,glob)**/.gitattributes")
	if err != nil || !uses {
		return false, err
	}
	if _, err := r.Run(ctx, "lfs", "version"); ExitCode(err) > 0 {
		return true, ErrNoLFS
	} else if err != nil {
		return true, err
	}
	return true, nil
}

// LFSStorage is where a git directory keeps the content of its Git LFS files.
func LFSStorage(gitDir string) string { return filepath.Join(gitDir, "lfs") }

// LFSAddress returns address in the form that git lfs needs. Unlike git, it
// does not take the plain path of a repository.
func LFSAddress(address string) string {
	if info, err := os.Stat(address); err != nil || !info.IsDir() {
		return address
	}
	path := filepath.ToSlash(address)
	if !strings.HasPrefix(path, "/") { // A Windows drive.
		path = "/" + path
	}
	return "file://" + path
}

// lfsFilter is what "git lfs install" sets. A checkout brings its own, because
// without it git would quietly check out the placeholders.
var lfsFilter = [][2]string{
	{"filter.lfs.clean", "git-lfs clean -- %f"},
	{"filter.lfs.smudge", "git-lfs smudge -- %f"},
	{"filter.lfs.process", "git-lfs filter-process"},
	{"filter.lfs.required", "true"},
}

var smudgeRE = regexp.MustCompile(`(?m)^fatal: (.*): smudge filter lfs failed`)

// explainLFS recognizes a checkout that failed for lack of a file's content.
func explainLFS(err error) error {
	var gitErr *Error
	if errors.As(err, &gitErr) {
		if m := smudgeRE.FindStringSubmatch(gitErr.Stderr); m != nil {
			return &MissingLFSFile{Name: m[1]}
		}
	}
	return err
}
