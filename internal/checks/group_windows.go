package checks

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// separate keeps Ctrl-C in the console away from a command, which is told to
// stop in another way.
func separate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// group is a program with everything it starts, as a Windows job. Windows
// stops the programs in it if this process ends without releasing them.
type group struct{ job windows.Handle }

func startGroup(cmd *exec.Cmd) (*group, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	g := &group{job}
	if err := g.limit(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	}
	// Windows denies access to a program that has ended already.
	if err != nil && err != windows.ERROR_ACCESS_DENIED {
		_ = cmd.Process.Kill()
		return nil, err
	}
	return g, nil
}

func (g *group) limit(flags uint32) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(g.job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// stop ends the programs. Windows has no way to ask them first.
func (g *group) stop() { _ = windows.TerminateJobObject(g.job, 1) }

// release leaves alone what the check left running.
func (g *group) release() { _ = g.limit(0) }

func exitCode(state *os.ProcessState) int { return state.ExitCode() }
