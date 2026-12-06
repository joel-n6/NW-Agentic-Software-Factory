//go:build darwin && cgo

package brokervault

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFilesystemACLRejectsGrantsAndPermitsRootAncestorDeny(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	chmod := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("/bin/chmod", append(args, path)...).CombinedOutput(); err != nil {
			t.Fatalf("configure disposable macOS ACL: %v, %s", err, output)
		}
	}
	t.Cleanup(func() { chmod("-N") })
	if err := CheckFilesystemACL(path, false); err != nil {
		t.Fatal(err)
	}
	chmod("+a", "everyone deny delete")
	if err := CheckFilesystemACL(path, true); err != nil {
		t.Fatalf("standard deny-only ancestor ACL refused: %v", err)
	}
	if err := CheckFilesystemACL(path, false); err == nil {
		t.Fatal("broker state accepted an extended ACL")
	}
	chmod("+a", "everyone allow list,search,delete_child")
	if err := CheckFilesystemACL(path, true); err == nil {
		t.Fatal("unexpected ACL grants were accepted after an earlier deny entry")
	}
	link := filepath.Join(filepath.Dir(path), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := CheckFilesystemACL(link, true); err == nil {
		t.Fatal("broker installation path accepted a symlink")
	}
}
