//go:build darwin || linux

package subscription

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func configureHarnessProcess(command *exec.Cmd) bool {
	// npm-installed Codex launches the native login in a child process.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return true
}

// harnessGroupAlive reports whether any process remains in the group the
// harness launcher led, including after the launcher itself has exited.
func harnessGroupAlive(pid int) bool { return syscall.Kill(-pid, 0) == nil }

func stopHarnessGroup(pid int) {
	if harnessGroupAlive(pid) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
