//go:build darwin || linux

package subscription

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const stopConfirmTimeout = 3 * time.Second

// harnessGroup pins one vendor harness's process group. A credential-free
// guardian leads the group and stays unreaped until cleanup ends, so the
// group ID cannot be reused while the console may still signal it.
type harnessGroup struct {
	guardian *exec.Cmd
	// members reaches EOF once the launcher and every process that
	// inherited its descriptor have exited.
	members *os.File
}

func startHarness(command *exec.Cmd) (*harnessGroup, error) {
	guardian := exec.Command("/bin/sleep", "3600")
	guardian.Dir, guardian.Env = "/", []string{"PATH=/usr/bin:/bin"}
	guardian.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := guardian.Start(); err != nil {
		return nil, err
	}
	group := &harnessGroup{guardian: guardian}
	read, write, err := os.Pipe()
	if err != nil {
		group.stop()
		return nil, err
	}
	group.members = read
	pgid := guardian.Process.Pid
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
	command.ExtraFiles = []*os.File{write}
	command.Cancel = func() error {
		err := syscall.Kill(-pgid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	err = command.Start()
	_ = write.Close()
	if err != nil {
		group.stop()
		return nil, err
	}
	return group, nil
}

// settle waits until the launcher's descendants exit or ctx ends.
func (g *harnessGroup) settle(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, g.members)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// stop kills the group and reports whether its end was confirmed. Sending
// the signal is not treated as proof that the processes exited.
func (g *harnessGroup) stop() bool {
	pgid := g.guardian.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	if g.members != nil {
		_ = g.members.Close()
	}
	reaped := make(chan struct{})
	go func() {
		_ = g.guardian.Wait()
		close(reaped)
	}()
	select {
	case <-reaped:
	case <-time.After(stopConfirmTimeout):
		return false
	}
	for deadline := time.Now().Add(stopConfirmTimeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		} else if err != nil && !errors.Is(err, syscall.EPERM) {
			return false
		}
	}
	return false
}
