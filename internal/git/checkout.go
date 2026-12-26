package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Checkout is a commit checked out on its own in a temporary directory.
//
// It is a small repository that borrows its objects, not a `git worktree`:
// git refuses the ref updates a worktree needs while a pre-receive hook runs.
// Being a real repository, it still lets checks call git.
type Checkout struct {
	Repo
	root string
}

// MergeConflict is returned when a branch does not merge cleanly.
type MergeConflict struct{ Files []string }

func (e *MergeConflict) Error() string {
	return "merge conflict in " + strings.Join(e.Files, ", ")
}

// NewCheckout checks out commit in a fresh directory called name. objectDirs
// are the object stores that hold the commit.
func NewCheckout(ctx context.Context, name, commit string, objectDirs []string) (_ *Checkout, err error) {
	root, err := os.MkdirTemp("", "proctor-")
	if err != nil {
		return nil, err
	}
	c := &Checkout{root: root}
	defer func() {
		if err != nil {
			_ = c.Close()
		}
	}()
	// macOS temporary directories are behind a symlink, which confuses tools
	// that compare paths.
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	c.Repo = At(filepath.Join(real, name))
	if err := os.Mkdir(c.Dir, 0o755); err != nil {
		return nil, err
	}
	// An empty template keeps the person's template hooks out.
	if _, err := c.Run(ctx, "init", "--quiet", "--template="); err != nil {
		return nil, err
	}
	var alternates strings.Builder
	for _, dir := range objectDirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		alternates.WriteString(filepath.ToSlash(abs) + "\n")
	}
	info := filepath.Join(c.Dir, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(alternates.String()), 0o644); err != nil {
		return nil, err
	}
	for _, kv := range [][2]string{
		{"core.longpaths", "true"}, // Windows limits paths to 260 characters otherwise.
		// Check out files as they were committed, on every system. Git for
		// Windows would otherwise give checks CRLF line endings. A project's
		// own .gitattributes still counts.
		{"core.autocrlf", "false"},
		{"core.eol", "lf"},
		{"core.hooksPath", filepath.ToSlash(filepath.Join(c.Dir, ".git", "hooks"))},
		{"advice.detachedHead", "false"},
	} {
		if _, err := c.Run(ctx, "config", kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	lfs, err := c.UsesLFS(ctx, commit)
	if err != nil {
		return nil, err
	}
	if lfs {
		// Git LFS finds the content next to the object stores.
		for _, kv := range lfsFilter {
			if _, err := c.Run(ctx, "config", kv[0], kv[1]); err != nil {
				return nil, err
			}
		}
	}
	if _, err := c.Run(ctx, "checkout", "--quiet", "--detach", commit); err != nil {
		return nil, fmt.Errorf("cannot check out %s: %w", commit, explainLFS(err))
	}
	return c, nil
}

// Merge merges commit into the checkout. The merge is not signed, because
// nobody may be there to unlock the key.
func (c *Checkout) Merge(ctx context.Context, commit, message string) error {
	_, err := c.Run(ctx, "merge", "--quiet", "--no-ff", "--no-gpg-sign", "--message", message, commit)
	if err == nil {
		return nil
	}
	var gitErr *Error
	if errors.As(err, &gitErr) {
		files, diffErr := c.Run(ctx, "-c", "core.quotePath=false", "diff", "--name-only", "--diff-filter=U")
		if diffErr == nil && files != "" {
			return &MergeConflict{Files: strings.Split(files, "\n")}
		}
	}
	return err
}

// Root is the temporary directory around the checkout, for files that must not
// appear inside it.
func (c *Checkout) Root() string { return c.root }

// Close deletes the checkout. Windows refuses to delete files and directories
// that are in use, so it tries for a moment before it gives up.
func (c *Checkout) Close() error {
	var err error
	for range 5 {
		if err = os.RemoveAll(c.root); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}
