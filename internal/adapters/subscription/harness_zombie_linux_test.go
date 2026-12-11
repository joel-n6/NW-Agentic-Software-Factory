//go:build linux

package subscription

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// On Linux, where nothing may reap an orphan, for example in a container
// whose first process does not, an exited harness child stays in its group
// as a zombie. A replacement sign-in must still end once every process has
// exited, rather than wait out its time limit. The helper runs in its own
// process, made a child subreaper so that it inherits the orphan and never
// reaps it.
func TestReplacementEndsWhenOnlyUnreapedChildrenRemain(t *testing.T) {
	command := exec.Command(os.Args[0], "-test.run=^TestUnreapedChildHelper$", "-test.v")
	command.Env = append(os.Environ(), "FACTORY_UNREAPED_CHILD_HELPER=1")
	output, err := command.CombinedOutput()
	if err == nil && strings.Contains(string(output), "--- SKIP: TestUnreapedChildHelper") {
		t.Skipf("helper skipped:\n%s", output)
	}
	if err != nil || !strings.Contains(string(output), "--- PASS: TestUnreapedChildHelper") {
		t.Fatalf("helper failed: %v\n%s", err, output)
	}
}

func TestUnreapedChildHelper(t *testing.T) {
	if os.Getenv("FACTORY_UNREAPED_CHILD_HELPER") != "1" {
		t.Skip("runs only as the helper of TestReplacementEndsWhenOnlyUnreapedChildrenRemain")
	}
	const prSetChildSubreaper = 36
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		t.Skipf("cannot become a child subreaper: %v", errno)
	}
	confirmInterval = 20 * time.Millisecond
	child := filepath.Join(t.TempDir(), "child")
	// The inner shell replaces the subshell, so the PID it records is the
	// process the helper adopts, whichever shell /bin/sh is.
	harness(t, "codex", `case "$*" in *status) echo 'Logged in using ChatGPT'; exit 0 ;; esac
( exec 3>&- </dev/null >/dev/null 2>&1; exec /bin/sh -c 'echo $$ > "`+child+`"; /bin/sleep 0.3' ) &
exit 0`)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	result, err := reserveAndStart(ctx, Codex, SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	if state := <-result; state != Unconfirmed {
		t.Fatalf("replacement with only an unreaped child left ended as %q", state)
	}
	pid, err := os.ReadFile(child)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/stat")
	if err != nil || !exited(strings.TrimSpace(string(pid))) {
		t.Fatalf("the child was not left unreaped, so the test proves nothing: %v %s", err, stat)
	}
	// Reap the adopted child, so the test leaves no zombie behind.
	orphan, err := strconv.Atoi(strings.TrimSpace(string(pid)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syscall.Wait4(orphan, nil, 0, nil); err != nil {
		t.Fatalf("reap the child: %v", err)
	}
}
