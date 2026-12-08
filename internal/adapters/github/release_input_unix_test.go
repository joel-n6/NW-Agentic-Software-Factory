//go:build darwin || linux

package github

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCandidateDescriptorRejectsLinkReplacedAfterLstat(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "candidate")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := root.Lstat("candidate"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(directory, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("original", path); err != nil {
		t.Fatal(err)
	}
	file, err := openCandidateDescriptor(root, "candidate")
	if file != nil {
		file.Close()
	}
	if !errors.Is(err, unix.ELOOP) {
		t.Fatalf("replaced candidate link was followed: %v", err)
	}
}

func TestReplacementFIFOOpenCannotBlockCandidateVerification(t *testing.T) {
	directory := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(directory, "candidate"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	done := make(chan error, 1)
	go func() {
		file, err := openCandidateDescriptor(root, "candidate")
		if err == nil {
			file.Close()
		}
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("opening a replaced FIFO blocked past the verification deadline")
	}
}
