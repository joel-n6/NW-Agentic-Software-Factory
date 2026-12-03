package control

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestActiveInstallationRejectsSameIDOnReplacementInode(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := contracts.SHA256([]byte("cold restore fixture"))
	prepare := func(path string) *os.Root {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		root, err := privateInstallRoot(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		if err := createReleaseFile(root, releaseMarker, 0o400, []byte(id)); err != nil {
			t.Fatal(err)
		}
		lock, err := root.OpenFile(registryLock, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := saveRegistry(root, lock, ownershipRegistry{contracts.Version, id, []repositoryOwner{}}); err != nil {
			t.Fatal(err)
		}
		return root
	}
	path, backup := filepath.Join(base, "installation"), filepath.Join(base, "backup")
	original := prepare(path)
	prepare(backup)
	pin := func(root *os.Root) (*Installation, *os.File) {
		t.Helper()
		lock, found, err := releaseGuard(t.Context(), root, false)
		if err != nil || found != id {
			t.Fatalf("cannot pin test installation: %s, %v", found, err)
		}
		t.Cleanup(func() { lock.Close() })
		installation, err := lockedInstallation(root, lock, found)
		if err != nil {
			t.Fatal(err)
		}
		return installation, lock
	}
	old, lease := pin(original)
	if err := old.checkReleaseRegistry(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(base, "held")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	requireReleaseError(t, contracts.CodeMissingLineage, func() error {
		return old.withRegistry(t.Context(), func(*os.Root, *os.File, ownershipRegistry) error {
			t.Fatal("old executable used the restored registry while holding the original inode")
			return nil
		})
	})
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := privateInstallRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	current, _ := pin(restored)
	if err := current.checkReleaseRegistry(t.Context()); err != nil {
		t.Fatalf("fresh process could not use the cold-restored installation: %v", err)
	}
}

func TestReleaseSelectionReconcilesVisiblePointerAfterUnconfirmedFlush(t *testing.T) {
	root := releaseTestRoot(t)
	requireReleaseError(t, contracts.CodeUnknown, func() error { return syncReleaseSelection(root) })
	if err := root.Mkdir("bin", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syncReleaseSelection(root); err != nil {
		t.Fatalf("valid selection directory did not flush: %v", err)
	}
	if err := root.Chmod("bin", 0o755); err != nil {
		t.Fatal(err)
	}
	next := ReleaseGeneration{GenerationSHA256: contracts.SHA256([]byte("selected pointer"))}
	requireReleaseError(t, contracts.CodeUnknown, func() error { return publishReleaseSelection(root, next) })
	assertSelectedRelease(t, root, next.GenerationSHA256)
	if err := root.Chmod("bin", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syncReleaseSelection(root); err != nil {
		t.Fatalf("could not reconcile the visible selection: %v", err)
	}
	assertSelectedRelease(t, root, next.GenerationSHA256)
}
