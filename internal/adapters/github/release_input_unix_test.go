//go:build darwin || linux

package github

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

func TestUnusableVerificationStagingHasTypedCause(t *testing.T) {
	_, err := privateVerificationDirIn(filepath.Join(t.TempDir(), "missing"), "verify-")
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing staging root was not unknown: %v", err)
	}
	_, err = privateVerificationDirIn("/tmp", "bad/prefix")
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown {
		t.Fatalf("failed staging creation was not unknown: %v", err)
	}
}

func TestVerificationStagingRejectsPreexistingContents(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "substituted-gh"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := secureVerificationStaging(dir); err == nil {
		t.Fatal("populated staging directory was accepted")
	}
}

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
