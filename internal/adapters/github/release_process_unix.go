//go:build darwin || linux

package github

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureVerifierProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func stopVerifierGroupAfterWait(cmd *exec.Cmd) error {
	group := -cmd.Process.Pid
	if err := syscall.Kill(group, 0); errors.Is(err, syscall.ESRCH) {
		return nil
	} else if err != nil && !errors.Is(err, syscall.EPERM) {
		return errors.Join(errVerifierShutdownUnconfirmed, err)
	}
	// A surviving group member inherited the verifier's temporary token.
	// Stop it even if the leader exited successfully, and withhold the receipt.
	if err := syscall.Kill(group, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return errors.Join(errVerifierShutdownUnconfirmed, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(group, 0); errors.Is(err, syscall.ESRCH) {
			return errors.New("verifier left an authenticated helper process")
		} else if err != nil && !errors.Is(err, syscall.EPERM) {
			return errors.Join(errVerifierShutdownUnconfirmed, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errVerifierShutdownUnconfirmed
}
