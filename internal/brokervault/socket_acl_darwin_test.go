//go:build darwin && cgo

package brokervault

import (
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBrokerSocketTraversalRequiresExactDirectoryACL(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged broker account")
	}
	uid := testSocketUID(t, "_www")
	otherUID := testSocketUID(t, "daemon")
	root := t.TempDir()
	path := filepath.Join(root, "run")
	dir := openSocketTestDirectory(t, path)
	if CheckBrokerSocketTraversal(dir, uid) || GrantBrokerSocketTraversal(dir, 0) == nil ||
		GrantBrokerSocketTraversal(dir, uint32(os.Geteuid())) == nil {
		t.Fatal("missing ACL, root, or broker owner was accepted")
	}
	if err := GrantBrokerSocketTraversal(dir, uid); err != nil {
		t.Fatal(err)
	}
	if GrantBrokerSocketTraversal(dir, uid) != nil || !CheckBrokerSocketTraversal(dir, uid) || CheckBrokerSocketTraversal(dir, otherUID) {
		t.Fatal("exact controller traversal ACL was not enforced and idempotent")
	}
	if GrantBrokerSocketTraversal(dir, otherUID) == nil || !CheckBrokerSocketTraversal(dir, uid) {
		t.Fatal("provisioning replaced an existing controller ACL")
	}
	if err := os.Chmod(path, 0710); err != nil {
		t.Fatal(err)
	}
	if CheckBrokerSocketTraversal(dir, uid) {
		t.Fatal("directory mode permitting group traversal was accepted")
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	for _, acl := range []string{"everyone deny delete", "user:daemon allow search", "user:_www allow list", "user:_www allow search,directory_inherit"} {
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "+a", acl, path).CombinedOutput(); err != nil {
			t.Fatalf("configure disposable ACL: %v: %s", err, output)
		}
		if CheckBrokerSocketTraversal(dir, uid) || GrantBrokerSocketTraversal(dir, uid) == nil {
			t.Fatalf("unexpected ACL was accepted or replaced: %s", acl)
		}
		// chmod may coalesce ACEs for the same user. Start the next case from
		// the exact installed policy regardless of how the fixture was stored.
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "-N", path).CombinedOutput(); err != nil {
			t.Fatalf("remove disposable ACL: %v: %s", err, output)
		}
		if err := GrantBrokerSocketTraversal(dir, uid); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(path, filepath.Join(root, "original")); err != nil {
		t.Fatal(err)
	}
	if newDir := openSocketTestDirectory(t, path); !CheckBrokerSocketTraversal(dir, uid) || CheckBrokerSocketTraversal(newDir, uid) {
		t.Fatal("ACL verification did not follow the opened directory identity")
	}
	if err := dir.Close(); err != nil || CheckBrokerSocketTraversal(dir, uid) || CheckBrokerSocketTraversal(nil, uid) {
		t.Fatal("closed or nil directory descriptor was accepted", err)
	}
}

func TestCrossAccountBrokerSocketTraversal(t *testing.T) {
	if os.Getenv("FACTORY_TEST_MACOS_SOCKET_ACL") != "1" {
		t.Skip("requires a disposable macOS host with sudo -n -u _www and daemon")
	}
	root, err := os.MkdirTemp("/private/tmp", "factory-socket-acl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chmod(root, 0711); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "run")
	dir := openSocketTestDirectory(t, path)
	if err := GrantBrokerSocketTraversal(dir, testSocketUID(t, "_www")); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(path, "gateway.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: sock})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// The directory alone must keep the unrelated UID from connecting,
	// even when both accounts would otherwise have access to the socket.
	if err := os.Chmod(sock, 0666); err != nil {
		t.Fatal(err)
	}
	const probe = `
import errno, os, socket, sys
uid, mode, directory, path = sys.argv[1:]
assert os.geteuid() == int(uid) and os.geteuid() != 0
try:
    os.listdir(directory)
except OSError as exc:
    assert exc.errno == errno.EACCES, exc
else:
    raise RuntimeError("client could list the private listener directory")
with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
    client.settimeout(2)
    try:
        client.connect(path)
    except OSError as exc:
        if mode == 'allow' or exc.errno != errno.EACCES:
            raise
    else:
        assert mode == 'allow', 'unrelated user connected to listener'
        client.sendall(b'1')
`
	verifyPeer := func(name, mode string) {
		t.Helper()
		uid := strconv.FormatUint(uint64(testSocketUID(t, name)), 10)
		cmd := exec.CommandContext(t.Context(), "/usr/bin/sudo", "-n", "-u", name,
			"/usr/bin/python3", "-I", "-S", "-c", probe, uid, mode, path, sock)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cross-account socket probe (%s, %s): %v: %s", name, mode, err, output)
		}
	}
	verifyReceived := func() {
		t.Helper()
		if err := listener.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := listener.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var message [1]byte
		if _, err := conn.Read(message[:]); err != nil || message[0] != '1' {
			t.Fatalf("allowed UID did not reach the listener: %v", err)
		}
	}
	// Verify the other UID can reach the identical socket when the
	// disposable directory permits all users to traverse it.
	if err := os.Chmod(path, 0711); err != nil {
		t.Fatal(err)
	}
	verifyPeer("daemon", "allow")
	verifyReceived()
	if err := os.Chmod(path, 0700); err != nil || !CheckBrokerSocketTraversal(dir, testSocketUID(t, "_www")) {
		t.Fatal("failed to restore the exact controller directory policy", err)
	}
	verifyPeer("daemon", "deny")
	verifyPeer("_www", "allow")
	verifyReceived()
}

func openSocketTestDirectory(t *testing.T, path string) *os.File {
	t.Helper()
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

func testSocketUID(t *testing.T, name string) uint32 {
	t.Helper()
	account, err := user.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil || uid == 0 || uid == uint64(os.Geteuid()) {
		t.Fatalf("invalid controller fixture UID for %s: %q", name, account.Uid)
	}
	return uint32(uid)
}
