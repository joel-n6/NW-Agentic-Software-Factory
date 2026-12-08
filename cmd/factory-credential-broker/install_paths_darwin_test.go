//go:build darwin && arm64 && cgo

package main

import (
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
)

func TestEnrollmentSocketRequiresPrivateControllerPath(t *testing.T) {
	// Match the native helper's 12-character suffix.
	safe := filepath.Join("/private/tmp", "nwfactory-connect-"+rand.Text()[:12])
	if err := os.Mkdir(safe, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(safe) })
	path := filepath.Join(safe, "credential.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if !validEnrollmentSocket(path, uint64(os.Geteuid())) || validEnrollmentSocket(path, uint64(os.Geteuid())+1) {
		t.Fatal("the socket must belong to the enrolled controller")
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if validEnrollmentSocket(path, uint64(os.Geteuid())) {
		t.Fatal("a socket writable by other users must be rejected")
	}
}

func TestSystemKeychainModeRejectsUnsafeMarkers(t *testing.T) {
	root := t.TempDir()
	if enabled, err := systemKeychainMode(root); enabled || err != nil {
		t.Fatalf("missing marker should select the login Keychain: enabled=%t, err=%v", enabled, err)
	}
	marker := filepath.Join(root, "keychain.mode")
	if err := os.Symlink(filepath.Join(root, "missing-mode"), marker); err != nil {
		t.Fatal(err)
	}
	if enabled, err := systemKeychainMode(root); enabled || err == nil {
		t.Fatalf("dangling symlink must fail closed: enabled=%t, err=%v", enabled, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("system\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if enabled, err := systemKeychainMode(root); enabled || err == nil {
		t.Fatalf("writable marker must fail closed: enabled=%t, err=%v", enabled, err)
	}
	if err := os.Chmod(marker, 0444); err != nil {
		t.Fatal(err)
	}
	if enabled, err := systemKeychainMode(root); os.Geteuid() != 0 && (enabled || err == nil) ||
		os.Geteuid() == 0 && (!enabled || err != nil) {
		t.Fatalf("expected an exact root-owned read-only marker: enabled=%t, err=%v", enabled, err)
	}
}

func TestReadinessOnlyRequiresBothPolicyDirectoriesToBeEmpty(t *testing.T) {
	state, guard := t.TempDir(), t.TempDir()
	if !emptyPolicyDirectories(state, guard) {
		t.Fatal("fresh protected directories should support readiness before funding")
	}
	link := filepath.Join(state, "guard-link")
	if err := os.Symlink(guard, link); err != nil {
		t.Fatal(err)
	}
	if emptyPolicyDirectories(guard, link) || emptyPolicyDirectories(guard, state) {
		t.Fatal("a symlink and a partial setup must both fail the readiness-only precondition")
	}
}

func TestGuardAllowsOnlyItsPrivateClosureDirectory(t *testing.T) {
	root := t.TempDir()
	name := brokerpolicy.ClosedLaunchDirectory
	check := func() error { return checkPrivateBrokerEntries(root, os.Geteuid(), name) }
	if err := check(); err != nil {
		t.Fatalf("administrator-provisioned empty guard must support initialization: %v", err)
	}
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// Each request checks only its controller's records. Starting the service
	// does not apply the top-level entry cap to every controller combined.
	for i := range 130 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", i)), []byte("{}"), 0400); err != nil {
			t.Fatal(err)
		}
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if checkPrivateBrokerEntries(root, os.Geteuid(), "") == nil {
		t.Fatal("ordinary spending state accepted a subdirectory")
	}
	if err := os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("guard accepted group-accessible closures")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow writeattr", dir).CombinedOutput(); err != nil {
		t.Fatalf("create fixture ACL: %v: %s", err, output)
	}
	if check() == nil {
		t.Fatal("guard accepted an extended write ACL on its closure directory")
	}
}
