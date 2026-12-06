//go:build darwin && arm64 && cgo

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
)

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
