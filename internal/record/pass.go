package record

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// passLife is how long a pass can be reused. What a check finds also depends on
// the computer, for example on installed tools, which change over time.
const passLife = 24 * time.Hour

// Pass is a commit that passed all its checks in the check command.
type Pass struct {
	Time   time.Time
	Checks []string // Such as "lint passed in 1.2s".
}

func passesDir(gate string) string { return filepath.Join(gate, "passes") }

// passFile is named after all that the checks can see of the project: the
// commit, which includes the check file, and the main it would land on.
func passFile(gate, base, commit string) string {
	if base == "" {
		base = "none"
	}
	return filepath.Join(passesDir(gate), commit+"-"+base)
}

// SavePass remembers that a commit passed, for a push of the same commit on top
// of the same main.
func SavePass(gate, base, commit string, checks []string) error {
	if err := os.MkdirAll(passesDir(gate), 0o755); err != nil {
		return err
	}
	prune(passesDir(gate), time.Now().Add(-passLife))
	file := passFile(gate, base, commit)
	if err := os.WriteFile(file+".new", []byte(strings.Join(checks, "\n")), 0o644); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// FindPass returns the pass for a push, or nil if there is none that counts.
func FindPass(gate, base, commit string) (*Pass, error) {
	file := passFile(gate, base, commit)
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) || err == nil && time.Since(info.ModTime()) > passLife {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return &Pass{Time: info.ModTime(), Checks: strings.Split(string(text), "\n")}, nil
}
