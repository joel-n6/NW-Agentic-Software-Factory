package operator

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Use a disposable Linux guest. The parent only arranges two distinct
// unprivileged accounts. No credentials or service installation are needed.
func TestNoticeSeparateUIDs(t *testing.T) {
	b := noticeFixture()
	b.ServiceUID, b.OperatorUID = 65533, 65534
	id := contracts.SHA256([]byte("synthetic hold"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if os.Geteuid() != 0 {
		path := os.Getenv("FACTORY_TEST_NOTICE_SOCKET")
		if path == "" {
			t.Skip("requires disposable Linux guest with UID switching")
		}
		switch uint32(os.Geteuid()) {
		case b.ServiceUID:
			l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			if err := os.Chmod(path, 0622); err != nil {
				t.Fatal(err)
			}
			ready := os.NewFile(3, "ready")
			if _, err := ready.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			ready.Close()
			if err := l.SetDeadline(time.Now().Add(7 * time.Second)); err != nil {
				t.Fatal(err)
			}
			for _, ack := range []string{"", id} {
				conn, err := l.AcceptUnix()
				if err != nil {
					t.Fatal(err)
				}
				err = b.ServeNotice(conn, func(got string, _ bool) (NoticeView, error) {
					if got != ack {
						t.Fatal("unexpected delivery")
					}
					return NoticeView{ID: id, Reason: "authority_unconfirmed", At: time.Now().UTC(), Acknowledged: got != ""}, nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		case b.OperatorUID:
			for _, ack := range []string{"", id} {
				v, err := b.Notice(ctx, path, ack, false)
				if err != nil || v.ID != id || v.Acknowledged != (ack != "") {
					t.Fatal(v, err)
				}
			}
		default:
			t.Fatal("unexpected identity")
		}
		return
	}
	if os.Getenv("FACTORY_TEST_DISPOSABLE_UIDS") != "1" {
		t.Skip("opt in only on a disposable Linux guest")
	}
	dir := socketDir(t)
	if err := os.Chown(dir, int(b.ServiceUID), int(b.ServiceUID)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	command := func(uid uint32) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestNoticeSeparateUIDs$")
		cmd.Env = []string{"FACTORY_TEST_NOTICE_SOCKET=" + filepath.Join(dir, "notice.sock")}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	server := command(b.ServiceUID)
	server.ExtraFiles = []*os.File{w}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	defer func() {
		if err := server.Wait(); err != nil {
			t.Error(err)
		}
	}()
	var ready [1]byte
	if _, err := io.ReadFull(r, ready[:]); err != nil || ready[0] != 1 {
		t.Fatal("server unavailable", err)
	}
	if err := command(b.OperatorUID).Run(); err != nil {
		t.Fatal(err)
	}
}
