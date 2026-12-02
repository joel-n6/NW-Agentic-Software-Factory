package candidate

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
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
		result.Binding.BaseRevision != request.Candidate.BaseRevision || result.Candidate != result.Binding.BaseRevision {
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
