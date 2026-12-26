package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dijgrid/proctor/internal/app"
)

const (
	guideStart = "<!-- " + app.Product + ":start -->"
	guideEnd   = "<!-- " + app.Product + ":end -->"

	agentsFile = "AGENTS.md"
	claudeFile = "CLAUDE.md"
)

// guide tells a coding agent what it cannot find out from the code. It stays
// short, because agents read it at the start of every session.
const guide = guideStart + `
## Landing work on ` + app.Branch + `

` + "`" + app.Branch + "`" + ` is protected by a local gate, Proctor. It runs the checks in ` + "`" + app.ChecksFile + "`" + ` on every push to ` + "`" + app.Branch + "`" + ` and refuses the push if one fails.

- To test your latest commit as the gate would, run ` + "`" + app.Command + ` check` + "`" + `.
- To land a branch, commit your work and run ` + "`" + app.Command + ` land` + "`" + `, or ` + "`" + app.Command + ` land <number>` + "`" + ` for a pull request. It merges the latest ` + "`" + app.Branch + "`" + `, runs the checks and lands the result.
- Landing can take longer than your command timeout, and goes on without you. ` + "`" + app.Command + ` status --wait` + "`" + ` picks it up again.
- If a check fails, the output says what failed and where the full log is. Fix the cause. Do not weaken the check.
- Never push to GitHub or merge there. The gate copies ` + "`" + app.Branch + "`" + ` to GitHub by itself.
- Changes to protected files (` + "`.proctor/`" + ` and what ` + "`.proctor/protected`" + ` lists) need the approval of the person you work for. Ask them to run ` + "`" + app.Command + ` approve` + "`" + `, and do not run it yourself.
` + guideEnd + "\n"

// writeGuide puts the guide in the files that coding agents read, and returns
// the names of those it changed.
func writeGuide(dir string) (changed []string, err error) {
	wrote, err := putGuide(filepath.Join(dir, agentsFile))
	if err != nil {
		return nil, err
	}
	if wrote {
		changed = append(changed, agentsFile)
	}

	// Claude Code reads only CLAUDE.md, which can import the other file.
	path := filepath.Join(dir, claudeFile)
	text, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		wrote, err = true, os.WriteFile(path, []byte("@"+agentsFile+"\n"), 0o644)
	case err != nil:
	case strings.Contains(string(text), "@"+agentsFile):
		wrote = false
	default:
		wrote, err = putGuide(path)
	}
	if err != nil {
		return nil, err
	}
	if wrote {
		changed = append(changed, claudeFile)
	}
	return changed, nil
}

// putGuide adds the guide to a file or brings it up to date. A file that
// mentions the tool outside the marks has its own instructions already.
func putGuide(path string) (changed bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	old, section := string(data), guide
	if strings.Contains(old, "\r\n") {
		section = strings.ReplaceAll(section, "\n", "\r\n")
	}
	text := section
	before, rest, started := strings.Cut(old, guideStart)
	_, after, ended := strings.Cut(rest, guideEnd)
	switch {
	case started && ended:
		text = before + strings.TrimRight(section, "\r\n") + after
	case strings.Contains(strings.ToLower(old), app.Product):
		return false, nil
	case strings.TrimSpace(old) != "":
		text = strings.TrimRight(old, "\r\n") + strings.Repeat(section[len(strings.TrimRight(section, "\r\n")):], 2) + section
	}
	if text == old {
		return false, nil
	}
	return true, os.WriteFile(path, []byte(text), 0o644)
}
