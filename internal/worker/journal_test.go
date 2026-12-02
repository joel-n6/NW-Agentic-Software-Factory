package worker

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestJournalLockConcurrentFirstAccess(t *testing.T) {
	const count = 12
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	path := t.TempDir()
	begin := make(chan struct{})
	acquired := make(chan os.FileInfo, count)
	var ready, done sync.WaitGroup
	var holders atomic.Int32
	for range count {
		root, err := os.OpenRoot(path)
		if err != nil {
			t.Fatal(err)
		}
		ready.Add(1)
		done.Go(func() {
			defer root.Close()
			ready.Done()
			<-begin
			file, err := lockJournal(ctx, root, capacityLock)
			if err != nil {
				t.Errorf("first lock access: %v", err)
				return
			}
			defer file.Close()
			if n := holders.Add(1); n != 1 {
				t.Errorf("%d simultaneous lock holders", n)
			}
			defer holders.Add(-1)
			info, err := file.Stat()
			if err != nil {
				t.Errorf("inspect held lock: %v", err)
				return
			}
			acquired <- info
		})
	}
	ready.Wait()
	close(begin)
	done.Wait()
	close(acquired)
	want, err := os.Lstat(filepath.Join(path, capacityLock))
	if err != nil || !privateFile(want) || want.Mode().Perm() != 0o600 {
		t.Fatalf("shared lock must be a private file: %v, %v", want, err)
	}
	for got := range acquired {
		if !os.SameFile(want, got) {
			t.Error("concurrent opens acquired different lock files")
		}
	}
}

func TestJournalLockRefusesUnsafeFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(path, lock string) error
	}{
		{"symlink to private file inside journal", func(path, lock string) error {
			if err := os.WriteFile(filepath.Join(path, "target"), nil, 0o600); err != nil {
				return err
			}
			return os.Symlink("target", lock)
		}},
		{"directory", func(_, lock string) error { return os.Mkdir(lock, 0o700) }},
		{"fifo", func(_, lock string) error { return unix.Mkfifo(lock, 0o600) }},
		{"group-readable file", func(_, lock string) error {
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				return err
			}
			return os.Chmod(lock, 0o640)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir()
			if err := tc.make(path, filepath.Join(path, capacityLock)); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			file, err := lockJournal(ctx, root, capacityLock)
			if err == nil {
				file.Close()
				t.Fatal("unsafe lock was acquired")
			}
		})
	}
}
