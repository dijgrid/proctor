package approval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dijgrid/proctor/internal/app"
	"github.com/dijgrid/proctor/internal/git"
)

const (
	identity  = "owner"
	namespace = app.Product // Keeps other SSH signatures from counting as approvals.
)

var (
	// ErrNoPassphrase means that the key would not keep agents out.
	ErrNoPassphrase = errors.New("the approval key has no passphrase, so an agent could use it")
	// ErrInAgent means that the key can be used without its passphrase.
	ErrInAgent = errors.New("the approval key is loaded in ssh-agent, so an agent could use it without the passphrase")
)

// Key is the person's approval key. It is used for nothing else, so that
// nothing has a reason to load it into ssh-agent or the macOS keychain, where
// an agent could use it without the passphrase.
type Key struct{ path string }

// KeyIn returns the approval key kept in the tool's home directory.
func KeyIn(home string) Key { return Key{filepath.Join(home, "approval_key")} }

func (k Key) Path() string { return k.path }

// Exists reports whether the key has been created.
func (k Key) Exists() (bool, error) {
	_, err := os.Stat(k.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Create makes a new key. ssh-keygen asks for the passphrase in the terminal.
func (k Key) Create(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(k.path), 0o755); err != nil {
		return err
	}
	if err := interactive(ctx, "-q", "-t", "ed25519", "-C", app.Product+" approvals", "-f", k.path); err != nil {
		return err
	}
	if err := k.Check(ctx); err != nil {
		return errors.Join(err, os.Remove(k.path), os.Remove(k.path+".pub"))
	}
	return nil
}

// Check makes sure that using the key takes its passphrase.
func (k Key) Check(ctx context.Context) error {
	open, err := run(ctx, nil, "-y", "-P", "", "-f", k.path)
	if err != nil {
		return err
	}
	if open {
		return ErrNoPassphrase
	}
	public, err := k.public()
	if err != nil {
		return err
	}
	tools, err := agentTools(ctx)
	if err != nil {
		return err
	}
	for _, tool := range tools {
		// Without SSH_AUTH_SOCK, the ssh-add that comes with Windows asks the
		// Windows agent service. With it, that service can go unnoticed.
		for _, env := range [][]string{os.Environ(), without("SSH_AUTH_SOCK")} {
			cmd := exec.CommandContext(ctx, tool, "-L")
			cmd.Env = env
			// This fails if there is no agent, which is fine.
			loaded, _ := cmd.Output()
			if strings.Contains(string(loaded), public) {
				return ErrInAgent
			}
		}
	}
	return ctx.Err()
}

// agentTools returns every ssh-add that could reach an agent. Windows can have
// two that know nothing of each other's agents: one from Git and its own.
func agentTools(ctx context.Context) ([]string, error) {
	tool, err := sshTool(ctx, "ssh-add")
	if err != nil {
		return nil, err
	}
	tools := []string{tool}
	if runtime.GOOS == "windows" {
		own := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh-add.exe")
		if _, err := os.Stat(own); err == nil {
			tools = append(tools, own)
		}
		if other, err := exec.LookPath("ssh-add"); err == nil {
			tools = append(tools, other)
		}
	}
	return tools, nil
}

// public returns the key's type and public part, without its comment.
func (k Key) public() (string, error) {
	text, err := os.ReadFile(k.path + ".pub")
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(text))
	if len(f) < 2 {
		return "", fmt.Errorf("%s.pub is not a public key", k.path)
	}
	return f[0] + " " + f[1], nil
}

// Sign asks for the passphrase in the terminal and signs the change.
func (k Key) Sign(ctx context.Context, c *Change) ([]byte, error) {
	dir, err := os.MkdirTemp("", "proctor-approval-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "statement")
	if err := os.WriteFile(file, []byte(c.Statement()), 0o600); err != nil {
		return nil, err
	}
	if err := interactive(ctx, "-q", "-Y", "sign", "-f", k.path, "-n", namespace, file); err != nil {
		return nil, fmt.Errorf("nothing was approved: %w", err)
	}
	return os.ReadFile(file + ".sig")
}

func signersPath(gate string) string { return filepath.Join(gate, "approvers") }

// Enroll makes the gate accept a key, unless it already has one. It reports
// whether the gate accepts this key.
func (k Key) Enroll(gate string) (bool, error) {
	public, err := k.public()
	if err != nil {
		return false, err
	}
	line := fmt.Sprintf("%s namespaces=\"%s\" %s\n", identity, namespace, public)
	f, err := os.OpenFile(signersPath(gate), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		current, err := os.ReadFile(signersPath(gate))
		return strings.Contains(string(current), public), err
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(line)
	return true, errors.Join(err, f.Close())
}

func verify(ctx context.Context, statement, signature, signers string) (bool, error) {
	return run(ctx, []byte(statement), "-Y", "verify", "-f", signers, "-I", identity, "-n", namespace, "-s", signature)
}

// run runs ssh-keygen for a yes or no answer.
func run(ctx context.Context, stdin []byte, args ...string) (bool, error) {
	tool, err := sshTool(ctx, "ssh-keygen")
	if err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Stdin, cmd.Env = bytes.NewReader(stdin), noAgentEnv()
	err = cmd.Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return err == nil, err
}

// interactive runs ssh-keygen with the person's terminal.
func interactive(ctx context.Context, args ...string) error {
	tool, err := sshTool(ctx, "ssh-keygen")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdin, os.Stdout, os.Stderr, noAgentEnv()
	// Ctrl-C reaches ssh-keygen too. Let it stop by itself, because it has
	// turned off the terminal's echo and needs to turn it back on.
	cmd.Cancel = func() error { return nil }
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ssh-keygen failed: %w", err)
	}
	return nil
}

// noAgentEnv makes ssh-keygen ask for the passphrase in the terminal. It would
// otherwise prefer ssh-agent, or a helper program that may remember passphrases.
func noAgentEnv() []string {
	env := without("SSH_AUTH_SOCK", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE")
	// Windows has an agent at a fixed address that is used if this is not set.
	return append(env, "SSH_AUTH_SOCK=no-agent", "SSH_ASKPASS_REQUIRE=never")
}

// without is the environment without some variables.
func without(names ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(names, strings.ToUpper(name)) {
			env = append(env, kv)
		}
	}
	return env
}

func sshTool(ctx context.Context, name string) (string, error) {
	tool, err := git.Tool(ctx, name)
	if err != nil {
		return "", fmt.Errorf("cannot find %s, which is part of OpenSSH: %w", name, err)
	}
	return tool, nil
}
