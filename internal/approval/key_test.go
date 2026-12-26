package approval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func makeKey(t *testing.T, passphrase string) Key {
	t.Helper()
	k := KeyIn(t.TempDir())
	tool, err := sshTool(context.Background(), "ssh-keygen")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(tool, "-q", "-t", "ed25519", "-N", passphrase, "-f", k.path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return k
}

func TestKeyNeedsAPassphrase(t *testing.T) {
	ctx := context.Background()
	if err := makeKey(t, "").Check(ctx); !errors.Is(err, ErrNoPassphrase) {
		t.Errorf("got %v for a key without a passphrase", err)
	}
	if err := makeKey(t, "secret").Check(ctx); err != nil {
		t.Errorf("got %v for a good key", err)
	}
}

func TestKeyInAgentIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the Windows agent service, which a test should not turn on")
	}
	// Socket paths have a short limit, which t.TempDir exceeds on macOS.
	dir, err := os.MkdirTemp("/tmp", "agent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	agent := exec.Command("ssh-agent", "-D", "-a", socket)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agent.Process.Kill(); _ = agent.Wait() }()

	askpass := filepath.Join(dir, "askpass")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\necho secret\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	k := makeKey(t, "secret")
	t.Setenv("SSH_AUTH_SOCK", socket)
	t.Setenv("SSH_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	// The agent takes a moment to start listening.
	if out, err := exec.Command("sh", "-c", `for i in 1 2 3 4 5 6 7 8 9 10; do [ -S "$SSH_AUTH_SOCK" ] && break; sleep 0.2; done; ssh-add "$0"`, k.path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := k.Check(context.Background()); !errors.Is(err, ErrInAgent) {
		t.Errorf("got %v for a key in ssh-agent", err)
	}
}
