//go:build darwin || linux

package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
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

func runVerifierProcess(ctx context.Context, cmd *exec.Cmd) error {
	// Keep a credential-free group leader waitable until all verifier children
	// have been stopped. Its unreaped PID pins the group identity, so cleanup
	// cannot signal an unrelated group after the verifier leader exits.
	guardian := exec.Command("/bin/sleep", "300")
	guardian.Env = []string{"PATH=/usr/bin:/bin"}
	guardian.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := guardian.Start(); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "verifier guardian at /bin/sleep is unavailable; this host cannot run isolated verification", err)
	}
	group := -guardian.Process.Pid
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: guardian.Process.Pid}
	cmd.Cancel = func() error {
		err := syscall.Kill(group, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	stopWatch := make(chan struct{})
	watchDone := make(chan error, 1)
	go func() {
		select {
		case <-ctx.Done():
			err := syscall.Kill(group, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				err = nil
			}
			watchDone <- err
		case <-stopWatch:
			watchDone <- nil
		}
	}()
	runErr := cmd.Run()
	close(stopWatch)
	watchErr := <-watchDone
	if ctxErr := ctx.Err(); ctxErr != nil {
		runErr = errors.Join(runErr, ctxErr)
	}
	stopErr := syscall.Kill(group, syscall.SIGKILL)
	if errors.Is(stopErr, syscall.ESRCH) {
		stopErr = nil
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- guardian.Wait() }()
	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-time.After(3 * time.Second):
		return errors.Join(runErr, errVerifierShutdownUnconfirmed, watchErr, stopErr)
	}
	if waitErr != nil {
		var exited *exec.ExitError
		if errors.As(waitErr, &exited) {
			waitErr = nil // SIGKILL is the expected guardian shutdown.
		}
	}
	if watchErr != nil || stopErr != nil || waitErr != nil {
		return errors.Join(runErr, errVerifierShutdownUnconfirmed, watchErr, stopErr, waitErr)
	}
	deadline := time.Now().Add(3 * time.Second)
	// A zombie helper can keep a Linux process group observable after SIGKILL.
	// Keep the result unknown; a group probe cannot prove that every member is
	// inert without a separate, portable live-process inventory.
	for time.Now().Before(deadline) {
		if err := syscall.Kill(group, 0); errors.Is(err, syscall.ESRCH) {
			return runErr
		} else if err != nil && !errors.Is(err, syscall.EPERM) {
			return errors.Join(runErr, errVerifierShutdownUnconfirmed, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.Join(runErr, errVerifierShutdownUnconfirmed)
}
