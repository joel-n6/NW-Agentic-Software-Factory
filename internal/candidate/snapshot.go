package candidate

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// SnapshotManifest identifies a portable input to independent review. No
// host path, test decision or publication authority is part of the manifest.
type SnapshotManifest struct {
	Binding      binding `json:"binding"`
	Revision     string  `json:"candidate_revision"`
	Tree         string  `json:"tree_object_id"`
	BundleSHA256 string  `json:"bundle_sha256"`
	BundleBytes  int64   `json:"bundle_bytes"`
}

type SnapshotResult struct {
	Manifest  SnapshotManifest `json:"manifest"`
	Directory string           `json:"directory"`
}

// restoredSnapshot reads a verified snapshot while its bare Git database exists.
type restoredSnapshot func(context.Context, string, SnapshotManifest) error

// Snapshot seals one exact revision of an operator-owned candidate. Replays
// read the published bundle, even if the working checkout has since advanced.
func Snapshot(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, revision string) (SnapshotResult, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	if !objectID(revision) {
		return SnapshotResult{}, contracts.Reject(contracts.CodeInvalid, "snapshot requires the full expected candidate commit ID")
	}
	wanted, key, err := bind(e, ref)
	if err != nil {
		return SnapshotResult{}, err
	}
	root, _, err := openRoot(path)
	if err != nil {
		return SnapshotResult{}, err
	}
	defer root.Close()
	attempt, err := openPrivate(root, key)
	if err != nil {
		return SnapshotResult{}, storageError("cannot open prepared attempt for snapshot", err)
	}
	defer attempt.Close()
	base, err := readPreparation(attempt, wanted)
	if err != nil {
		return SnapshotResult{}, err
	}
	name := snapshotName(revision)
	if _, err := attempt.Lstat(name); err == nil {
		return storedSnapshot(ctx, attempt, name, base.Binding, revision, "", true, nil)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return SnapshotResult{}, storageError("cannot inspect existing snapshot", err)
	}
	if err := e.Validate(time.Now().UTC()); err != nil {
		return SnapshotResult{}, err
	}
	current, err := inspect(ctx, filepath.Join(attempt.Name(), "repo"), base.Binding)
	if err != nil {
		return SnapshotResult{}, err
	}
	if current.Candidate != revision {
		return SnapshotResult{}, contracts.Reject(contracts.CodeConflict, "candidate HEAD differs from the requested snapshot")
	}
	stage := ".snapshot-" + rand.Text()
	if err := attempt.Mkdir(stage, 0o700); err != nil {
		return SnapshotResult{}, storageError("cannot stage candidate snapshot", err)
	}
	defer attempt.RemoveAll(stage)
	staging, err := openPrivate(attempt, stage)
	if err != nil {
		return SnapshotResult{}, storageError("cannot open snapshot staging directory", err)
	}
	defer staging.Close()
	bundle, err := staging.OpenFile("candidate.bundle", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return SnapshotResult{}, storageError("cannot create candidate bundle", err)
	}
	writeErr := runGit(ctx, current.Worktree, nil, &boundedWriter{target: bundle, remaining: maxRepositoryBytes},
		"bundle", "create", "--version=3", "-", "HEAD")
	if err := errors.Join(writeErr, bundle.Sync(), bundle.Close()); err != nil {
		return SnapshotResult{}, storageError("cannot write bounded candidate bundle", err)
	}
	manifest, err := verifyBundle(ctx, staging, "candidate.bundle", current.Binding, revision, "", nil)
	if err != nil {
		return SnapshotResult{}, err
	}
	if manifest.Tree != current.Tree {
		return SnapshotResult{}, contracts.Reject(contracts.CodeConflict, "restored candidate tree differs from the inspected tree")
	}
	if err := writeRecord(staging, "manifest.json", manifest); err != nil {
		return SnapshotResult{}, storageError("cannot seal snapshot manifest", err)
	}
	if err := attempt.Rename(stage, name); err != nil {
		if errors.Is(err, unix.EEXIST) || errors.Is(err, unix.ENOTEMPTY) {
			return storedSnapshot(ctx, attempt, name, current.Binding, revision, "", true, nil)
		}
		return SnapshotResult{}, storageError("cannot publish local snapshot", err)
	}
	if err := syncDirectory(attempt); err != nil {
		return SnapshotResult{}, storageError("snapshot publication is unconfirmed", err)
	}
	return SnapshotResult{manifest, filepath.Join(attempt.Name(), name)}, nil
}

func storedSnapshot(ctx context.Context, attempt *os.Root, name string, expected binding, revision, bundleSHA256 string, syncPublished bool, read restoredSnapshot) (SnapshotResult, error) {
	dir, err := openPrivate(attempt, name)
	if err != nil {
		return SnapshotResult{}, storageError("cannot open stored snapshot", err)
	}
	defer dir.Close()
	var recorded SnapshotManifest
	if err := readRecord(dir, "manifest.json", &recorded); err != nil {
		return SnapshotResult{}, storageError("snapshot manifest is unavailable", err)
	}
	if !contracts.IsDigest(recorded.BundleSHA256) || bundleSHA256 != "" && recorded.BundleSHA256 != bundleSHA256 {
		return SnapshotResult{}, contracts.Reject(contracts.CodeConflict, "stored snapshot manifest differs from the expected bundle digest")
	}
	actual, err := verifyBundle(ctx, dir, "candidate.bundle", expected, revision, recorded.BundleSHA256, func(ctx context.Context, repo string, actual SnapshotManifest) error {
		if actual != recorded {
			return contracts.Reject(contracts.CodeConflict, "restored bundle differs from its recorded manifest")
		}
		if read != nil {
			return read(ctx, repo, actual)
		}
		return nil
	})
	if err != nil {
		return SnapshotResult{}, err
	}
	if syncPublished {
		if err := syncDirectory(attempt); err != nil {
			return SnapshotResult{}, storageError("snapshot publication is unconfirmed", err)
		}
	}
	return SnapshotResult{actual, dir.Name()}, nil
}

// Restore into an empty object database. Existing candidate or source objects
// would hide a missing base, a truncated history or prerequisites.
func verifyBundle(ctx context.Context, dir *os.Root, name string, b binding, revision, expectedSHA256 string, read restoredSnapshot) (SnapshotManifest, error) {
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 ||
		info.Size() == 0 || info.Size() > maxRepositoryBytes {
		return SnapshotManifest{}, storageError("snapshot requires a bounded private bundle", err)
	}
	file, err := dir.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return SnapshotManifest{}, storageError("cannot open candidate bundle", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return SnapshotManifest{}, storageError("candidate bundle changed during open", err)
	}
	tmp, err := os.MkdirTemp("", "factory-snapshot-verify-")
	if err != nil {
		return SnapshotManifest{}, storageError("cannot create independent Git object store", err)
	}
	defer os.RemoveAll(tmp)
	bundle := file
	if expectedSHA256 != "" {
		bundle, err = copyReviewedBundle(ctx, tmp, file, info.Size(), expectedSHA256)
		if err != nil {
			return SnapshotManifest{}, err
		}
		defer bundle.Close()
	}
	if _, err := gitText(ctx, tmp, "init", "--quiet", "--bare", "--template=", "--object-format="+b.ObjectFormat); err != nil {
		return SnapshotManifest{}, storageError("cannot initialize independent Git object store", err)
	}
	hash := sha256.New()
	content := &io.LimitedReader{R: bundle, N: maxRepositoryBytes + 1}
	var heads bytes.Buffer
	err = runGit(ctx, tmp, io.TeeReader(content, hash), &boundedWriter{target: &heads, remaining: 4096},
		"bundle", "unbundle", "-")
	size := maxRepositoryBytes + 1 - content.N
	if err != nil || size != info.Size() || heads.String() != revision+" HEAD\n" {
		return SnapshotManifest{}, contracts.WithCause(contracts.CodeConflict, "bundle failed restoration for the expected single commit", err)
	}
	if _, err := gitText(ctx, tmp, "fsck", "--strict", "--no-reflogs", revision); err != nil {
		return SnapshotManifest{}, storageError("restored Git history did not verify", err)
	}
	if _, err := gitText(ctx, tmp, "merge-base", "--is-ancestor", b.BaseRevision, revision); err != nil {
		return SnapshotManifest{}, contracts.WithCause(contracts.CodeConflict, "restored history does not contain the enrolled base", err)
	}
	tree, err := gitText(ctx, tmp, "rev-parse", "--verify", "--end-of-options", revision+"^{tree}")
	if err != nil || !objectID(tree) {
		return SnapshotManifest{}, storageError("restored candidate lacks its tree", err)
	}
	manifest := SnapshotManifest{b, revision, tree, hex.EncodeToString(hash.Sum(nil)), size}
	if read != nil {
		if err := read(ctx, tmp, manifest); err != nil {
			return SnapshotManifest{}, err
		}
	}
	return manifest, nil
}

func copyReviewedBundle(ctx context.Context, dir string, source io.Reader, size int64, expectedSHA256 string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, storageError("cannot stage reviewed bundle", err)
	}
	copyFile, err := os.CreateTemp(dir, "reviewed-bundle-")
	if err != nil {
		return nil, storageError("cannot stage reviewed bundle", err)
	}
	// Unlink this private copy so the verified input remains bound to the
	// open descriptor when Git reads it.
	if err := os.Remove(copyFile.Name()); err != nil {
		copyFile.Close()
		return nil, storageError("cannot isolate reviewed bundle copy", err)
	}
	hash := sha256.New()
	copied, err := io.Copy(io.MultiWriter(copyFile, hash), io.LimitReader(bundleCopyReader{ctx, source}, size+1))
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		copyFile.Close()
		return nil, storageError("cannot read reviewed bundle", err)
	}
	if copied != size || hex.EncodeToString(hash.Sum(nil)) != expectedSHA256 {
		copyFile.Close()
		return nil, contracts.Reject(contracts.CodeConflict, "Git bundle differs from its reviewed SHA-256")
	}
	if _, err := copyFile.Seek(0, io.SeekStart); err != nil {
		copyFile.Close()
		return nil, storageError("cannot rewind reviewed bundle copy", err)
	}
	return copyFile, nil
}

type bundleCopyReader struct {
	ctx    context.Context
	source io.Reader
}

func (r bundleCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

// ReadSnapshot independently verifies the existing snapshot and confirms the
// publication of its directory entry.
func ReadSnapshot(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, revision string) (SnapshotResult, error) {
	return readSnapshot(ctx, path, e, ref, revision, "", true, nil)
}

// InspectSnapshot verifies a retained snapshot against the exact reviewed bundle
// digest. Its independent object store is removed before returning.
func InspectSnapshot(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, revision, bundleSHA256 string) (SnapshotResult, error) {
	if !contracts.IsDigest(bundleSHA256) {
		return SnapshotResult{}, contracts.Reject(contracts.CodeInvalid, "snapshot inspection requires the exact reviewed bundle digest")
	}
	return readSnapshot(ctx, path, e, ref, revision, bundleSHA256, false, nil)
}

func readSnapshot(ctx context.Context, path string, e contracts.Enrollment, ref contracts.LaunchRef, revision, bundleSHA256 string, syncPublished bool, read restoredSnapshot) (SnapshotResult, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	if !objectID(revision) {
		return SnapshotResult{}, contracts.Reject(contracts.CodeInvalid, "snapshot requires the exact candidate commit")
	}
	wanted, key, err := bind(e, ref)
	if err != nil {
		return SnapshotResult{}, err
	}
	root, _, err := openRoot(path)
	if err != nil {
		return SnapshotResult{}, err
	}
	defer root.Close()
	attempt, err := openPrivate(root, key)
	if err != nil {
		return SnapshotResult{}, storageError("cannot open exact candidate snapshot lineage", err)
	}
	defer attempt.Close()
	base, err := readPreparation(attempt, wanted)
	if err != nil {
		return SnapshotResult{}, err
	}
	return storedSnapshot(ctx, attempt, snapshotName(revision), base.Binding, revision, bundleSHA256, syncPublished, read)
}

func snapshotName(revision string) string {
	return "snapshot-" + contracts.SHA256([]byte(revision))
}
