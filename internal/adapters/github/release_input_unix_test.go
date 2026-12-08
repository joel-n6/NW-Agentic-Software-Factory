//go:build darwin || linux

package github

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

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
