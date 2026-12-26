// Package git runs the git command line.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ZeroOID prefixes the all-zero object ID that git uses for "no such ref".
const ZeroOID = "0000000000000000000000000000000000000000"

// Error is a git command that exited with a failure.
type Error struct {
	Args   []string
	Code   int
	Stdout string
	Stderr string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit code %d", e.Code)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

// ExitCode returns the exit code of a failed git command, or -1 if err is
// anything else.
func ExitCode(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

// Repo runs git in one directory.
type Repo struct {
	Dir   string
	Env   []string
	Input string // What git reads on its standard input.
}

// At returns a Repo for dir that ignores any repository named by the
// environment, such as the GIT_DIR that git sets for hooks.
func At(dir string) Repo { return Repo{Dir: dir, Env: CleanEnv()} }

// Run runs git and returns its standard output without trailing newlines.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = r.Dir, r.Env
	if r.Input != "" {
		cmd.Stdin = strings.NewReader(r.Input)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", &Error{Args: args, Code: exit.ExitCode(), Stdout: out.String(), Stderr: errOut.String()}
	}
	if err != nil {
		return "", fmt.Errorf("cannot run git: %w", err)
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// Test runs a git command that answers yes with exit code 0 and no with 1.
func (r Repo) Test(ctx context.Context, args ...string) (bool, error) {
	_, err := r.Run(ctx, args...)
	if ExitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// Commit resolves rev to a commit ID. It returns "" if there is no such commit.
func (r Repo) Commit(ctx context.Context, rev string) (string, error) {
	out, err := r.Run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if ExitCode(err) > 0 {
		return "", nil
	}
	return out, err
}

// Config reads one config value. It returns "" if the key is not set.
func (r Repo) Config(ctx context.Context, args ...string) (string, error) {
	out, err := r.Run(ctx, append([]string{"config"}, args...)...)
	if ExitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// repoEnv lists the variables that tie git to one repository or push. The
// first part is the output of `git rev-parse --local-env-vars`.
var repoEnv = map[string]bool{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_CONFIG":                       true,
	"GIT_CONFIG_PARAMETERS":            true,
	"GIT_CONFIG_COUNT":                 true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_IMPLICIT_WORK_TREE":           true,
	"GIT_GRAFT_FILE":                   true,
	"GIT_INDEX_FILE":                   true,
	"GIT_NO_REPLACE_OBJECTS":           true,
	"GIT_REPLACE_REF_BASE":             true,
	"GIT_PREFIX":                       true,
	"GIT_SHALLOW_FILE":                 true,
	"GIT_COMMON_DIR":                   true,

	"GIT_QUARANTINE_PATH": true,
	"GIT_NAMESPACE":       true,
}

// CleanEnv is the current environment without repository-specific variables.
func CleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		name = strings.ToUpper(name)
		if repoEnv[name] || strings.HasPrefix(name, "GIT_PUSH_OPTION_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// Shell finds the POSIX shell that runs the checks. On Windows that is the one
// that ships with Git for Windows, which is usually not on the PATH.
func Shell(ctx context.Context) (string, error) {
	if runtime.GOOS != "windows" {
		return "/bin/sh", nil
	}
	// bin\sh.exe also puts the usual Unix tools on the PATH, so it wins.
	if sh := bundled(ctx, `bin\sh.exe`, `usr\bin\sh.exe`); sh != "" {
		return sh, nil
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return "", errors.New("cannot find sh.exe, which is part of Git for Windows: https://gitforwindows.org")
	}
	return sh, nil
}

// Tool finds a command that ships with Git for Windows and is a normal part of
// other systems.
func Tool(ctx context.Context, name string) (string, error) {
	if runtime.GOOS == "windows" {
		if tool := bundled(ctx, `usr\bin\`+name+`.exe`); tool != "" {
			return tool, nil
		}
	}
	return exec.LookPath(name)
}

// bundled looks for a file in the Git for Windows installation. It returns ""
// if there is none.
func bundled(ctx context.Context, names ...string) string {
	execPath, err := At("").Run(ctx, "--exec-path")
	if err != nil {
		return ""
	}
	dir := filepath.FromSlash(execPath)
	for {
		for _, name := range names {
			file := filepath.Join(dir, name)
			if _, err := os.Stat(file); err == nil {
				return file
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
