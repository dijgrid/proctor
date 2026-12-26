// Package approval handles the person's sign-off on protected files.
//
// An approval is an SSH signature over a statement that names the project and
// the exact contents of the protected files before and after a change. The gate
// keeps the public key that it accepts, so nothing in a push can change it.
package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
)

const (
	// configDir is always protected, and holds the list of what else is.
	configDir = ".proctor"
	// ListFile names more protected files and directories, one per line.
	ListFile = configDir + "/protected"
)

// Change is a change to protected files.
type Change struct {
	project  string
	from, to string // Digests of all protected files on each side.
	Paths    []string
}

// Compare finds the changes to protected files between base, which is "" if
// there is no main yet, and head. It returns nil if there are none.
func Compare(ctx context.Context, repo git.Repo, project, base, head string) (*Change, error) {
	// Files count as protected if either side says so. Otherwise a push could
	// drop a file from the list and change it in one go.
	headList, err := readList(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	protected := append([]string{configDir}, headList...)
	before := map[string]string{}
	if base != "" {
		// A bad line that is already on main must not block the push that fixes it.
		baseList, err := readList(ctx, repo, base)
		var bad *ListError
		if err != nil && !errors.As(err, &bad) {
			return nil, err
		}
		protected = append(protected, baseList...)
		if before, err = files(ctx, repo, base, protected); err != nil {
			return nil, err
		}
	}
	after, err := files(ctx, repo, head, protected)
	if err != nil {
		return nil, err
	}
	c := &Change{project: project, from: digest(before), to: digest(after)}
	for name, entry := range after {
		if before[name] != entry {
			c.Paths = append(c.Paths, name)
		}
	}
	for name := range before {
		if _, kept := after[name]; !kept {
			c.Paths = append(c.Paths, name)
		}
	}
	if len(c.Paths) == 0 {
		return nil, nil
	}
	sort.Strings(c.Paths)
	return c, nil
}

// Statement is the text that gets signed. It covers where the change starts as
// well as where it ends, so that an old approval cannot be used to go back to
// an earlier version of the files.
func (c *Change) Statement() string {
	return fmt.Sprintf("%s approval v1\nproject %s\nfrom %s\nto %s\n", app.Product, c.project, c.from, c.to)
}

// ListError is a line that cannot be used in the list of protected files.
type ListError struct {
	Line int
	Text string
}

func (e *ListError) Error() string {
	return fmt.Sprintf("%s line %d: %q is not a file or directory path inside the project", ListFile, e.Line, e.Text)
}

func readList(ctx context.Context, repo git.Repo, commit string) ([]string, error) {
	text, err := repo.Run(ctx, "cat-file", "blob", commit+":"+ListFile)
	if git.ExitCode(err) > 0 {
		return nil, nil // There is no list.
	}
	if err != nil {
		return nil, err
	}
	return parseList(text)
}

// parseList returns every usable line, and an error for the first that is not.
func parseList(text string) (list []string, err error) {
	for i, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := path.Clean(line)
		if name == "." || name == ".." || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") || strings.ContainsAny(name, `\*?[`) {
			if err == nil {
				err = &ListError{Line: i + 1, Text: line}
			}
			continue
		}
		list = append(list, name)
	}
	return list, err
}

// files returns the mode and object ID of each protected file in a commit.
func files(ctx context.Context, repo git.Repo, commit string, protected []string) (map[string]string, error) {
	out, err := repo.Run(ctx, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, line := range strings.Split(out, "\x00") {
		if entry, name, ok := strings.Cut(line, "\t"); ok && covers(protected, name) {
			found[name] = entry
		}
	}
	return found, nil
}

// covers reports whether name is a protected file or is inside a protected
// directory. It ignores case, because on macOS and Windows a file that differs
// only in case would take the place of the protected one in the checkout.
func covers(protected []string, name string) bool {
	name = strings.ToLower(name)
	for _, p := range protected {
		p = strings.ToLower(p)
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

func digest(files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s\t%s\x00", files[name], name)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// signaturePath is where a gate keeps the signature for a change.
func (c *Change) signaturePath(gate string) string {
	sum := sha256.Sum256([]byte(c.Statement()))
	return filepath.Join(gate, "approvals", hex.EncodeToString(sum[:])+".sig")
}

// Approved reports whether the gate holds a valid approval for the change.
func (c *Change) Approved(ctx context.Context, gate string) (bool, error) {
	signature := c.signaturePath(gate)
	for _, file := range []string{signature, signersPath(gate)} {
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return verify(ctx, c.Statement(), signature, signersPath(gate))
}

// Save stores a signature in the gate if it is valid there.
func (c *Change) Save(ctx context.Context, gate string, signature []byte) error {
	file := c.signaturePath(gate)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, signature, 0o644); err != nil {
		return err
	}
	ok, err := c.Approved(ctx, gate)
	if err == nil && !ok {
		err = errors.New("the gate does not accept this signature")
	}
	if err != nil {
		os.Remove(file)
	}
	return err
}
