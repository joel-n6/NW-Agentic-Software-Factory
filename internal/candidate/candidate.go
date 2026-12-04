// Package candidate prepares an operator-authorized local Git checkout for one launch.
package candidate

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const workspaceTimeout = 30 * time.Second

type binding struct {
	SchemaVersion    int                 `json:"schema_version"`
	EnrollmentSHA256 string              `json:"enrollment_sha256"`
	Launch           contracts.LaunchRef `json:"launch"`
	BaseRevision     string              `json:"base_revision"`
	ParentRevision   string              `json:"parent_revision,omitempty"`
	ObjectFormat     string              `json:"object_format"`
}

// Result identifies the prepared base or a verified current commit and tree.
type Result struct {
	Binding         binding `json:"binding"`
	Worktree        string  `json:"worktree"`
	WorkspaceSHA256 string  `json:"workspace_sha256"`
	Candidate       string  `json:"candidate_revision"`
	Tree            string  `json:"tree_object_id"`
}

type preparation struct {
	Binding binding `json:"binding"`
	Tree    string  `json:"tree_object_id"`
}

func Prepare(ctx context.Context, path string, enrollment contracts.Enrollment, launch contracts.LaunchRef) (Result, error) {
	return prepareAt(ctx, path, enrollment, launch, time.Now().UTC())
}

func (b binding) startingRevision() string {
	if b.ParentRevision != "" {
		return b.ParentRevision
	}
	return b.BaseRevision
}

// PrepareDraftRepair copies only verified objects from the original sealed
// bundle. The enrolled repository and the earlier candidate stay untouched.
func PrepareDraftRepair(ctx context.Context, path string, enrollment contracts.Enrollment, launch, original contracts.LaunchRef,
	view contracts.DeliveryReviewInput) (Result, error) {
	if launch.Scope != original.Scope || launch.Run == original.Run || view.ParentRevision != "" {
		return Result{}, contracts.Reject(contracts.CodeConflict, "repair requires a separate scoped launch and an original candidate")
	}
	var prepared Result
	_, _, err := readReviewedCandidate(ctx, path, enrollment, original, view, func(ctx context.Context, restored ReviewedCandidate) error {
		var err error
		prepared, err = prepareFrom(ctx, path, enrollment, launch, time.Now().UTC(), view.CandidateRevision,
			repository{restored.ObjectDirectory, restored.ObjectFormat})
		return err
	})
	return prepared, err
}

func prepareAt(ctx context.Context, path string, enrollment contracts.Enrollment, launch contracts.LaunchRef, now time.Time) (Result, error) {
	return prepareFrom(ctx, path, enrollment, launch, now, "", repository{})
}

func prepareFrom(ctx context.Context, path string, enrollment contracts.Enrollment, launch contracts.LaunchRef, now time.Time,
	parent string, restored repository) (Result, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	wanted, key, err := bind(enrollment, launch)
	if err != nil {
		return Result{}, err
	}
	wanted.ParentRevision = parent
	root, canonical, err := openRoot(path)
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	readExisting := func() (Result, error) {
		result, err := readPrepared(root, canonical, key, wanted)
		if err == nil && result.Binding.ParentRevision != wanted.ParentRevision {
			return Result{}, contracts.Reject(contracts.CodeConflict, "candidate launch already has a different starting revision")
		}
		return result, err
	}
	if _, err := root.Lstat(key); err == nil {
		return readExisting()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Result{}, storageError("cannot inspect existing candidate reservation", err)
	}
	if err := enrollment.Validate(now); err != nil {
		return Result{}, err
	}
	source, err := sourceRepo(ctx, enrollment.RepositoryPath, wanted.BaseRevision)
	if err != nil {
		return Result{}, err
	}
	if contains(canonical, source.path) || contains(source.path, canonical) {
		return Result{}, contracts.Reject(contracts.CodeInvalid, "candidate storage must be separate from its source repository")
	}
	wanted.ObjectFormat = source.format
	if parent != "" {
		if restored.format != source.format {
			return Result{}, contracts.Reject(contracts.CodeConflict, "repair bundle differs from the enrolled Git object format")
		}
		source = restored
	}

	if err := root.Mkdir(key, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return readExisting()
		}
		return Result{}, storageError("cannot reserve candidate directory", err)
	}
	if err := syncDirectory(root); err != nil {
		return Result{}, storageError("cannot sync candidate reservation", err)
	}
	dir, err := openPrivate(root, key)
	if err != nil {
		return Result{}, storageError("cannot open candidate reservation", err)
	}
	defer dir.Close()
	if err := writeRecord(dir, "intent.json", wanted); err != nil {
		return Result{}, storageError("cannot save candidate intent", err)
	}
	worktree := filepath.Join(canonical, key, "repo")
	if err := materialize(ctx, source, dir, worktree, wanted.startingRevision()); err != nil {
		return Result{}, err
	}
	result, err := inspect(ctx, worktree, wanted)
	if err != nil {
		return Result{}, err
	}
	if result.Candidate != wanted.startingRevision() {
		return Result{}, contracts.Reject(contracts.CodeConflict, "prepared checkout differs from its reviewed starting revision")
	}
	if err := writeRecord(dir, "prepared.json", preparation{Binding: wanted, Tree: result.Tree}); err != nil {
		return Result{}, storageError("cannot publish candidate preparation", err)
	}
	return result, nil
}

func Inspect(ctx context.Context, path string, enrollment contracts.Enrollment, launch contracts.LaunchRef) (Result, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	wanted, key, err := bind(enrollment, launch)
	if err != nil {
		return Result{}, err
	}
	root, canonical, err := openRoot(path)
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	prepared, err := readPrepared(root, canonical, key, wanted)
	if err != nil {
		return Result{}, err
	}
	return inspect(ctx, prepared.Worktree, prepared.Binding)
}

func readPrepared(root *os.Root, canonical, key string, wanted binding) (Result, error) {
	dir, err := openPrivate(root, key)
	if err != nil {
		return Result{}, contracts.WithCause(contracts.CodeMissingLineage, "candidate reservation is not available", err)
	}
	defer dir.Close()
	result, err := readPreparedAt(dir, canonical, key, wanted)
	if err != nil {
		return Result{}, err
	}
	if err := syncDirectory(dir); err != nil {
		return Result{}, storageError("cannot confirm candidate preparation durability", err)
	}
	return result, nil
}

// readPreparedAt validates released preparation records without syncing them.
func readPreparedAt(dir *os.Root, canonical, key string, wanted binding) (Result, error) {
	ready, err := readPreparation(dir, wanted)
	if err != nil {
		return Result{}, err
	}
	if info, err := dir.Lstat("repo"); err != nil || !info.IsDir() {
		return Result{}, storageError("prepared candidate checkout is unavailable", err)
	}
	return resultAt(filepath.Join(canonical, key, "repo"), ready.Binding, ready.Binding.startingRevision(), ready.Tree), nil
}

func readPreparation(dir *os.Root, wanted binding) (preparation, error) {
	var intent binding
	if err := readRecord(dir, "intent.json", &intent); err != nil {
		return preparation{}, storageError("candidate reservation has unconfirmed intent", err)
	}
	wanted.ObjectFormat = intent.ObjectFormat
	if wanted.ParentRevision == "" {
		wanted.ParentRevision = intent.ParentRevision
	}
	if intent != wanted || !supportedFormat(intent.ObjectFormat) ||
		(intent.ParentRevision != "" && (!objectID(intent.ParentRevision) || intent.ParentRevision == intent.BaseRevision)) {
		return preparation{}, contracts.Reject(contracts.CodeConflict, "stored candidate differs from the enrolled launch")
	}
	var ready preparation
	if err := readRecord(dir, "prepared.json", &ready); err != nil {
		return preparation{}, storageError("candidate preparation is unconfirmed", err)
	}
	if ready.Binding != intent || !objectID(ready.Tree) {
		return preparation{}, storageError("candidate preparation receipt changed", nil)
	}
	return ready, nil
}

func resultAt(worktree string, b binding, revision, tree string) Result {
	return Result{Binding: b, Worktree: worktree, WorkspaceSHA256: contracts.SHA256([]byte(worktree)), Candidate: revision, Tree: tree}
}

func bind(enrollment contracts.Enrollment, launch contracts.LaunchRef) (binding, string, error) {
	// Readback remains available after an enrollment expires.
	if err := enrollment.Validate(enrollment.IssuedAt); err != nil {
		return binding{}, "", err
	}
	if err := launch.Validate(); err != nil {
		return binding{}, "", err
	}
	if launch.Scope != enrollment.Scope {
		return binding{}, "", contracts.Reject(contracts.CodeConflict, "launch scope differs from enrollment")
	}
	digest, err := contracts.Digest(enrollment)
	if err != nil {
		return binding{}, "", err
	}
	key, err := contracts.Digest(launch)
	return binding{SchemaVersion: contracts.Version, EnrollmentSHA256: digest, Launch: launch,
		BaseRevision: enrollment.BaseRevision}, key, err
}

func openRoot(path string) (*os.Root, string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) == string(filepath.Separator) {
		return nil, "", contracts.Reject(contracts.CodeInvalid, "candidate root must be an absolute private directory")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, "", contracts.WithCause(contracts.CodeInvalid, "candidate root is unavailable", err)
	}
	for ancestor := canonical; ; ancestor = filepath.Dir(ancestor) {
		if _, err := os.Lstat(filepath.Join(ancestor, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return nil, "", contracts.Reject(contracts.CodeInvalid, "candidate root must be outside Git worktrees")
		}
		if _, head := os.Lstat(filepath.Join(ancestor, "HEAD")); head == nil {
			if _, objects := os.Lstat(filepath.Join(ancestor, "objects")); objects == nil {
				return nil, "", contracts.Reject(contracts.CodeInvalid, "candidate root must be outside Git metadata")
			}
		}
		if ancestor == filepath.Dir(ancestor) {
			break
		}
	}
	parent, err := os.OpenRoot(filepath.Dir(canonical))
	if err != nil {
		return nil, "", storageError("cannot pin candidate root parent", err)
	}
	defer parent.Close()
	root, err := openPrivate(parent, filepath.Base(canonical))
	if err != nil {
		return nil, "", contracts.WithCause(contracts.CodeInvalid, "candidate root must be an operator-owned mode 0700 directory", err)
	}
	return root, canonical, nil
}

func openPrivate(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0o700 || owner.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("not a private operator directory")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, errors.New("candidate directory changed while opening")
	}
	return dir, nil
}

func contains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(relative)
}

func writeRecord(dir *os.Root, name string, value any) error {
	temp := ".pending-" + rand.Text()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer dir.Remove(temp)
	if err := errors.Join(json.NewEncoder(f).Encode(value), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := dir.Link(temp, name); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func readRecord(dir *os.Root, name string, value any) error {
	f, err := dir.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || owner.Uid != uint32(os.Geteuid()) {
		return errors.New("candidate record must be a private regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, jsoninput.MaxBytes+1))
	if err != nil {
		return err
	}
	return jsoninput.Decode(raw, value)
}

func syncDirectory(dir *os.Root) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func storageError(message string, err error) error {
	return contracts.WithCause(contracts.CodeUnknown, message, err)
}
