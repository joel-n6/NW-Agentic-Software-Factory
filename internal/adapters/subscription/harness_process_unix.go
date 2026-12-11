//go:build darwin || linux

package subscription

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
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
	// stopped records that the group was already stopped, and confirmed
	// whether that stop was confirmed, so a later stop or release reports
	// the same result.
	stopped, confirmed bool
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
		empty, onlyExited := g.empty(ctx)
		if empty {
			return true
		}
		if onlyExited {
			// Only processes that have exited but were never reaped are
			// listed. A listing is a snapshot: a process can start and be
			// missed while it is taken. Killing the group reaches any such
			// process, and nothing can start after it, so the group has
			// ended if the stop confirms it.
			return g.stop()
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(confirmInterval):
		}
	}
}

// pgrepPath lists a process group's members. Tests replace it.
var pgrepPath = "/usr/bin/pgrep"

// inspectable reports whether group membership can be read at all. It lists
// a throwaway process in a group of its own, as drain lists a harness group,
// and requires that process to appear. (macOS pgrep leaves out its own
// ancestors, so the console's own group cannot serve.) Without it, drain
// could never see a harness group empty, so a sign-in that must prove its
// processes exited would wait out its time limit and expire.
func inspectable(ctx context.Context) bool {
	probe := exec.Command("/bin/sleep", "30")
	probe.Dir, probe.Env = "/", []string{"PATH=/usr/bin:/bin"}
	probe.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := probe.Start(); err != nil {
		return false
	}
	defer func() {
		_ = probe.Process.Kill()
		_ = probe.Wait()
	}()
	pid := strconv.Itoa(probe.Process.Pid)
	list := exec.CommandContext(ctx, pgrepPath, "-g", pid)
	list.Dir, list.Env = "/", []string{"PATH=/usr/bin:/bin"}
	output, err := list.Output()
	if err != nil || ctx.Err() != nil {
		return false
	}
	return slices.Contains(strings.Fields(string(output)), pid)
}

// empty reports whether the group lists no process but the guardian, and,
// failing that, whether every other process it lists has exited. A failed
// listing reports neither.
func (g *harnessGroup) empty(ctx context.Context) (empty, exitedOnly bool) {
	guardian := strconv.Itoa(g.guardian.Process.Pid)
	members, ok := listGroup(ctx, guardian, guardian)
	if !ok {
		return false, false
	}
	return len(members) == 0, allExited(members)
}

// onlyExited reports whether every member of the process group, other than
// except, has exited. A failed listing is not proof of that. A listing is a
// snapshot, so this is proof that the group ended only once the group has
// been killed, when no process can start in it.
func onlyExited(ctx context.Context, group, except string) bool {
	members, ok := listGroup(ctx, group, except)
	return ok && allExited(members)
}

func allExited(members []string) bool {
	for _, pid := range members {
		if !exited(pid) {
			return false
		}
	}
	return true
}

// listGroup lists a process group's members other than except.
func listGroup(ctx context.Context, group, except string) ([]string, bool) {
	list := exec.CommandContext(ctx, pgrepPath, "-g", group)
	list.Dir, list.Env = "/", []string{"PATH=/usr/bin:/bin"}
	output, err := list.Output()
	if err != nil || ctx.Err() != nil {
		return nil, false
	}
	var members []string
	for _, pid := range strings.Fields(string(output)) {
		if pid != except {
			members = append(members, pid)
		}
	}
	return members, true
}

// procRoot holds Linux process status, and zombiesListed is whether an
// unreaped process can linger in a group listing. Tests replace them.
var (
	procRoot      = "/proc"
	zombiesListed = runtime.GOOS == "linux"
	// mountInfo describes the mount of procRoot, to tell whether it hides
	// other users' processes.
	mountInfo = "/proc/self/mountinfo"
)

// procShowsAll reports whether procRoot lists every process. With
// hidepid=2 (or invisible), processes of other users are hidden, so a
// listing showing only exited members could miss a running one, and the
// zombie handling is not used. A mount table that cannot be read counts as
// hiding.
func procShowsAll() bool {
	table, err := os.ReadFile(mountInfo)
	if err != nil {
		return false
	}
	// The last mount at procRoot is the one in effect.
	shows := false
	for _, line := range strings.Split(string(table), "\n") {
		// Fields: ID, parent, device, root, mount point, options, ...,
		// "-", type, source, super options.
		fields := strings.Fields(line)
		separator := slices.Index(fields, "-")
		if len(fields) < 5 || fields[4] != procRoot || separator < 0 || separator+3 >= len(fields) {
			continue
		}
		shows = fields[separator+1] == "proc"
		for _, option := range strings.Split(fields[separator+3], ",") {
			if option == "hidepid=2" || option == "hidepid=invisible" {
				shows = false
			}
		}
	}
	return shows
}

// exited reports whether a listed process has exited but not been reaped.
// On Linux, where nothing may reap an orphan (for example in a container
// whose first process does not), such a zombie still appears in its group,
// yet it cannot run or write credentials. A process whose state cannot be
// read counts as running; one that has gone since it was listed has exited.
// macOS reaps orphans, so a listed process there is treated as running.
func exited(pid string) bool {
	if !zombiesListed || !procShowsAll() {
		return false
	}
	if _, err := strconv.ParseUint(pid, 10, 32); err != nil {
		return false
	}
	stat, err := os.ReadFile(procRoot + "/" + pid + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	// The state and thread count are taken from one read of the same
	// record, after the command name, which is in parentheses and may
	// itself contain parentheses and spaces. A leader whose main thread
	// exited reads as a zombie while its other threads run on, so the
	// process has ended only when it has one thread left.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return false
	}
	fields := strings.Fields(string(stat[end+1:]))
	// fields[0] is the state (field 3 of stat); fields[17] is num_threads
	// (field 20).
	return len(fields) > 17 && fields[0] == "Z" && fields[17] == "1"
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
	if g.stopped {
		return g.confirmed
	}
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
	if !g.stopped {
		g.stopped, g.confirmed = true, g.kill()
	}
	return g.confirmed
}

func (g *harnessGroup) kill() bool {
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
	ctx, cancel := context.WithTimeout(context.Background(), stopConfirmTimeout)
	defer cancel()
	for ctx.Err() == nil {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		} else if err != nil && !errors.Is(err, syscall.EPERM) {
			return false
		}
		// The signal reaches zombies too, so a group left with only
		// unreaped processes has also ended. After the kill no process can
		// start in the group, so one listing shows that.
		if zombiesListed && onlyExited(ctx, strconv.Itoa(pgid), "") {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
