package checks

import (
	"context"
	"os/exec"
	"strings"

	"github.com/dijgrid/proctor/internal/git"
)

const planFSCommand = "planfs git validate-commits"

// PlanFS is what setup adds to the file of a project that has a .planfs folder.
const PlanFS = `
# Every commit must name an open PlanFS task. Put a # in front to turn this off.
planfs: ` + planFSCommand + ` "$PROCTOR_COMMITS"
`

// PlanFSInstall gets a PlanFS that has the command.
const PlanFSInstall = "npm install -g planfs-cli@latest"

// NeedsPlanFS reports whether a check failed only because PlanFS is missing or
// too old. A PlanFS without the command fails with the same exit code as one
// that found a bad commit, so its message has to tell them apart.
func (f *Failure) NeedsPlanFS() bool {
	return strings.Contains(f.Command, planFSCommand) &&
		(f.ExitCode == exitNotFound || strings.Contains(f.Output, `Given: "validate-commits"`))
}

// PlanFSReady reports whether the installed PlanFS has the command.
func PlanFSReady(ctx context.Context, dir string) bool {
	shell, err := git.Shell(ctx)
	if err != nil {
		return false
	}
	command := planFSCommand + " HEAD..HEAD" // An empty range has nothing to fail on.
	cmd := exec.CommandContext(ctx, shell, "-c", command)
	cmd.Dir, cmd.Env = dir, git.CleanEnv()
	output, _ := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		return false
	}
	f := Failure{Check: Check{Command: command}, ExitCode: cmd.ProcessState.ExitCode(), Output: string(output)}
	return !f.NeedsPlanFS()
}
