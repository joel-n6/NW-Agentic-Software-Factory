package operator

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TestOtherLocalUID runs as root in a disposable Linux guest to exercise the
// actual filesystem permissions with an independent unprivileged process.
func TestOtherLocalUID(t *testing.T) {
	if target := os.Getenv("FACTORY_TEST_OTHER_UID_SOCKET"); target != "" {
		if os.Geteuid() != 65534 {
			t.Fatal("child did not run under the selected unprivileged UID")
		}
		conn, err := net.Dial("unix", target)
		if conn != nil {
			_ = conn.Close()
		}
		if !errors.Is(err, syscall.EACCES) {
			t.Fatalf("expected OS permission denial to other UID, got %v", err)
		}
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("use a disposable root Linux guest to spawn a process under another UID")
	}
	path := filepath.Join(socketDir(t), "operator.sock")
	s, err := Bind(t.Context(), path, func(context.Context, uint32, Request) (contracts.Admission, error) {
		return contracts.Admission{}, errors.New("unexpected admitted operation")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	child := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestOtherLocalUID$")
	child.Env = []string{"FACTORY_TEST_OTHER_UID_SOCKET=" + path}
	child.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("other-UID check: %v: %s", err, out)
	}
}
