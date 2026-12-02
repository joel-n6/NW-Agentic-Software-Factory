package candidate

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// WorkerInput seals a synthetic README snapshot from the prepared, clean base.
// The worker never receives a Git directory or an arbitrary file selection.
func WorkerInput(ctx context.Context, path string, enrollment contracts.Enrollment, request contracts.LaunchRequest) (string, error) {
	if request.Kind != contracts.KindCandidateEdit || request.Candidate == nil {
		return "", contracts.Reject(contracts.CodeInvalid, "candidate worker input requires an exact candidate request")
	}
	if enrollment.Worker != nil {
		return "", contracts.Reject(contracts.CodeConflict, "managed worker enrollments require their own dispatch path")
	}
	if err := enrollment.Validate(time.Now().UTC()); err != nil {
		return "", err
	}
	result, err := Inspect(ctx, path, enrollment, request.Ref)
	if err != nil {
		return "", err
	}
	if result.Binding.EnrollmentSHA256 != request.Candidate.EnrollmentSHA256 ||
		result.Binding.BaseRevision != request.Candidate.BaseRevision || result.Candidate != result.Binding.BaseRevision ||
		result.WorkspaceSHA256 != request.Candidate.WorkspaceSHA256 {
		return "", contracts.Reject(contracts.CodeConflict, "candidate workspace differs from the requested enrolled base")
	}
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	data, err := gitOutput(ctx, result.Worktree, int64(len(contracts.CandidateFixtureBase)), "cat-file", "blob", result.Candidate+":README.md")
	if err != nil || string(data) != contracts.CandidateFixtureBase {
		return "", contracts.WithCause(contracts.CodeConflict, "candidate edit supports only the fixed synthetic README", err)
	}
	// Refuse an executable or substituted checkout file even when the committed
	// blob happens to contain the same bytes.
	info, err := os.Lstat(filepath.Join(result.Worktree, "README.md"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 {
		return "", contracts.WithCause(contracts.CodeConflict, "candidate README must be a regular nonexecutable file", err)
	}
	return string(data), nil
}

// WorkerImport identifies the scoped fixed file after atomic local import.
type WorkerImport struct {
	Ref          contracts.LaunchRef `json:"ref"`
	BaseRevision string              `json:"base_revision"`
	File         string              `json:"file"`
	ResultSHA256 string              `json:"result_sha256"`
}

// ImportWorkerResult transfers the actual receipt bytes into one exact prepared
// checkout. Callers obtain receipt from the host's trusted worker journal.
func ImportWorkerResult(ctx context.Context, path string, enrollment contracts.Enrollment, request contracts.LaunchRequest, receipt contracts.LaunchReceipt) (WorkerImport, error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	in, err := request.Invocation()
	if err != nil {
		return WorkerImport{}, err
	}
	o := receipt.Observation
	if request.Kind != contracts.KindCandidateEdit || receipt.Ref != request.Ref || receipt.RequestDigest != in.RequestDigest ||
		receipt.State != contracts.LaunchExited || receipt.LeaseOccupied || receipt.CancelRequestedAt != nil ||
		o == nil || o.Validate(in) != nil || o.Candidate == nil || len(o.Candidate.Result) == 0 {
		return WorkerImport{}, contracts.Reject(contracts.CodeConflict, "import requires the completed matching candidate receipt")
	}
	wanted, key, err := bind(enrollment, request.Ref)
	if err != nil {
		return WorkerImport{}, err
	}
	if wanted.EnrollmentSHA256 != request.Candidate.EnrollmentSHA256 || wanted.BaseRevision != request.Candidate.BaseRevision {
		return WorkerImport{}, contracts.Reject(contracts.CodeConflict, "receipt differs from the selected candidate enrollment or base")
	}
	root, canonical, err := openRoot(path)
	if err != nil {
		return WorkerImport{}, err
	}
	defer root.Close()
	attempt, err := openPrivate(root, key)
	if err != nil {
		return WorkerImport{}, storageError("cannot open candidate attempt for import", err)
	}
	defer attempt.Close()
	intent, err := attempt.OpenFile("intent.json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return WorkerImport{}, storageError("cannot open candidate intent for import", err)
	}
	defer intent.Close()
	if err := unix.Flock(int(intent.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return WorkerImport{}, contracts.WithCause(contracts.CodeConflict, "candidate already being imported or unavailable", err)
	}
	prepared, err := readPrepared(root, canonical, key, wanted)
	if err != nil {
		return WorkerImport{}, err
	}
	if prepared.WorkspaceSHA256 != request.Candidate.WorkspaceSHA256 {
		return WorkerImport{}, contracts.Reject(contracts.CodeConflict, "receipt belongs to a different prepared workspace")
	}
	return importWorkerFile(ctx, attempt, prepared, o.Candidate)
}

func importWorkerFile(ctx context.Context, attempt *os.Root, prepared Result, artifact *contracts.CandidateObservation) (WorkerImport, error) {
	const name = "README.md"
	repo, err := openPrivate(attempt, "repo")
	if err != nil {
		return WorkerImport{}, storageError("cannot pin the prepared checkout", err)
	}
	defer repo.Close()
	current, original, err := readFixtureFile(repo, name)
	if err != nil {
		return WorkerImport{}, contracts.WithCause(contracts.CodeConflict, "cannot verify the candidate file baseline", err)
	}
	alreadyImported := current == string(artifact.Result)
	wantStatus := ""
	if alreadyImported {
		wantStatus = " M README.md\x00"
	} else if current != contracts.CandidateFixtureBase {
		return WorkerImport{}, contracts.Reject(contracts.CodeConflict, "candidate file differs from the reviewed base")
	}
	checked, err := inspectWithStatus(ctx, prepared.Worktree, prepared.Binding, wantStatus)
	if err != nil {
		return WorkerImport{}, err
	}
	if checked.Candidate != prepared.Binding.BaseRevision || checked.Tree != prepared.Tree {
		return WorkerImport{}, contracts.Reject(contracts.CodeConflict, "candidate head or tree differs from the reviewed base")
	}
	result := WorkerImport{Ref: prepared.Binding.Launch, BaseRevision: prepared.Binding.BaseRevision, File: name, ResultSHA256: artifact.ResultSHA256}
	if alreadyImported {
		if err := syncDirectory(repo); err != nil {
			return WorkerImport{}, storageError("candidate import durability is unconfirmed", err)
		}
		return result, nil
	}
	staging, err := attempt.Open(".")
	if err != nil {
		return WorkerImport{}, storageError("cannot pin the candidate staging directory", err)
	}
	defer staging.Close()
	checkout, err := repo.Open(".")
	if err != nil {
		return WorkerImport{}, storageError("cannot pin the candidate checkout for replacement", err)
	}
	defer checkout.Close()
	temp := ".candidate-result-" + rand.Text()
	f, err := attempt.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, original.Mode().Perm())
	if err != nil {
		return WorkerImport{}, storageError("cannot stage the candidate result", err)
	}
	defer attempt.Remove(temp)
	_, err = f.Write(artifact.Result)
	if err := errors.Join(err, f.Chmod(original.Mode().Perm()), f.Sync(), f.Close()); err != nil {
		return WorkerImport{}, storageError("cannot sync the candidate result", err)
	}
	if bytes, info, err := readFixtureFile(repo, name); err != nil || bytes != current ||
		!os.SameFile(original, info) || original.Mode() != info.Mode() {
		return WorkerImport{}, contracts.WithCause(contracts.CodeConflict, "candidate baseline changed during import", err)
	}
	linked, pathErr := attempt.Lstat("repo")
	opened, openErr := checkout.Stat()
	if pathErr != nil || openErr != nil || !os.SameFile(linked, opened) {
		return WorkerImport{}, contracts.WithCause(contracts.CodeConflict, "candidate checkout changed during import", errors.Join(pathErr, openErr))
	}
	if err := ctx.Err(); err != nil {
		return WorkerImport{}, storageError("candidate import was interrupted before replacement", err)
	}
	// Use the already opened directories and leaf names so rename never
	// resolves a substituted checkout path or follows the target file.
	if err := unix.Renameat(int(staging.Fd()), temp, int(checkout.Fd()), name); err != nil {
		return WorkerImport{}, storageError("cannot replace the checked candidate file", err)
	}
	if err := errors.Join(checkout.Sync(), staging.Sync()); err != nil {
		return WorkerImport{}, storageError("candidate import durability is unconfirmed", err)
	}
	return result, nil
}

func readFixtureFile(repo *os.Root, name string) (string, os.FileInfo, error) {
	f, err := repo.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 {
		return "", nil, errors.Join(err, errors.New("candidate must be a regular nonexecutable file"))
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(len(contracts.CandidateFixtureResult)+1)))
	return string(data), info, err
}
