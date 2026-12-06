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

func TestPrivateBrokerFileACLChecksOpenedInode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	open := func(path string) *os.File {
		t.Helper()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	file := open(path)
	if !CheckPrivateBrokerFileACL(file) {
		t.Fatal("private file without an ACL was refused")
	}
	acl := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("/bin/chmod", args...).CombinedOutput(); err != nil {
			t.Fatalf("configure disposable file ACL: %v, %s", err, output)
		}
	}
	acl("+a", "everyone deny write", path)
	if CheckPrivateBrokerFileACL(file) {
		t.Fatal("private state accepted a deny-only extended ACL")
	}
	acl("-N", path)
	acl("+a", "everyone allow read", path)
	moved := filepath.Join(dir, "retired")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if !CheckPrivateBrokerFileACL(open(path)) || CheckPrivateBrokerFileACL(file) {
		t.Fatal("ACL check used the replacement path instead of the opened inode")
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	directory, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if CheckPrivateBrokerFileACL(file) || CheckPrivateBrokerFileACL(nil) || CheckPrivateBrokerFileACL(directory) {
		t.Fatal("ACL check accepted a closed, missing, or non-regular file")
	}
}
