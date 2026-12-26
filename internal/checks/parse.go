// Package checks reads and runs a project's check definition.
package checks

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
)

// Check is one named shell command.
type Check struct {
	Name    string
	Command string
}

// ErrNone means the file defines no checks.
var ErrNone = errors.New(app.ChecksFile + " has no checks in it")

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Parse reads lines of the form "name: command". Blank lines and lines that
// start with # are ignored.
func Parse(text string) ([]Check, error) {
	var list []Check
	seen := map[string]int{}
	text = strings.TrimPrefix(text, "\ufeff") // Some Windows editors add this mark.
	for i, line := range strings.Split(text, "\n") {
		n := i + 1
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, command, ok := strings.Cut(line, ":")
		name, command = strings.TrimSpace(name), strings.TrimSpace(command)
		switch {
		case !ok || command == "":
			return nil, fmt.Errorf("%s line %d: expected \"name: command\", got %q", app.ChecksFile, n, line)
		case !nameRE.MatchString(name):
			return nil, fmt.Errorf("%s line %d: check name %q may only use letters, digits, - and _", app.ChecksFile, n, name)
		case seen[name] != 0:
			return nil, fmt.Errorf("%s line %d: check %q is already defined on line %d", app.ChecksFile, n, name, seen[name])
		}
		seen[name] = n
		list = append(list, Check{name, command})
	}
	if len(list) == 0 {
		return nil, ErrNone
	}
	return list, nil
}

// Starter is the file that setup writes into a project that has none.
const Starter = `# Checks that must pass before a push can land on main.
# One per line, as "name: command". They run in this order, from the root of a
# clean checkout, and stop at the first failure. Commands run in sh on every
# system, including Windows.
#
# To look at the commits themselves, use: git log $PROCTOR_COMMITS
#
# Examples:
#   lint: npm run lint
#   test: npm test
#   build: npm run build
#
# GitHub can refuse commits that show an email address you keep private. This
# check stops every address but GitHub's noreply ones before they land:
#   emails: ! git log --format='%ae%n%ce' $PROCTOR_COMMITS | grep -vE '^noreply@|@users\.noreply\.github\.com$'
`
