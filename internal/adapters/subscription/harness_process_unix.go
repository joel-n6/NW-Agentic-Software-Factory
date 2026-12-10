//go:build darwin || linux

package subscription

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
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

// settle waits until the launcher's descendants exit or ctx ends. When
// confirm is set it is polled meanwhile, and settle reports whether it
// returned true before the descendants exited.
func (g *harnessGroup) settle(ctx context.Context, confirm func() bool) bool {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, g.members)
		close(done)
	}()
	var tick <-chan time.Time
	if confirm != nil {
		ticker := time.NewTicker(confirmInterval)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-done:
			return false
		case <-ctx.Done():
			return false
		case <-tick:
			if confirm() {
				return true
			}
		}
	}
}

// drain waits, after the tracking pipe closes, until no process other than
// the guardian remains in the group, or ctx ends. A child can close the
// inherited descriptor and keep running, so pipe EOF alone does not show the
// harness has exited. The guardian keeps the group ID from being reused, so
// the membership read refers to this harness. drain reports whether the
// group was seen empty; a membership read that fails counts as not empty.
func (g *harnessGroup) drain(ctx context.Context) bool {
	for {
		if g.empty(ctx) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(confirmInterval):
		}
	}
}

func (g *harnessGroup) empty(ctx context.Context) bool {
	guardian := strconv.Itoa(g.guardian.Process.Pid)
	list := exec.CommandContext(ctx, "/usr/bin/pgrep", "-g", guardian)
	list.Dir, list.Env = "/", []string{"PATH=/usr/bin:/bin"}
	output, err := list.Output()
	if err != nil || ctx.Err() != nil {
		return false
	}
	for _, pid := range strings.Fields(string(output)) {
		if pid != guardian {
			return false
		}
	}
	return true
}

// lockProfile takes an exclusive, non-blocking lock on a vendor profile
// directory, creating it owner-only if the harness has not yet done so. The
// descriptor is close-on-exec, so no harness inherits the lock.
func lockProfile(directory string) (*os.File, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, ErrUnavailable
	}
	lock, err := os.Open(directory)
	if err != nil {
		return nil, ErrUnavailable
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, ErrUnavailable
	}
	return lock, nil
}

// release ends supervision after a confirmed sign-in without signalling the
// remaining members, such as a browser the vendor opened. Only the guardian
// is stopped, so the console never signals this group again.
func (g *harnessGroup) release() bool {
	_ = g.guardian.Process.Kill()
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
		return true
	case <-time.After(stopConfirmTimeout):
		return false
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
