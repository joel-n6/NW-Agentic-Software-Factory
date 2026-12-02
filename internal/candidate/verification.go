package candidate

import (
	"context"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// VerificationInput reads a bounded immutable Git blob from the exact
// operator-prepared snapshot. A moving checkout or a different candidate
// cannot select what the independent verifier executes.
func VerificationInput(ctx context.Context, root string, enrollment contracts.Enrollment, request contracts.LaunchRequest) (string, error) {
	return VerificationInputFor(ctx, root, enrollment, request, nil)
}

// VerificationInputFor checks the separately pinned CLI definition before
// reading its candidate source. A nil definition retains the fixed verifier.
func VerificationInputFor(ctx context.Context, root string, enrollment contracts.Enrollment, request contracts.LaunchRequest, definition *contracts.PythonCLICheck) (string, error) {
	check := request.Verification
	if check == nil {
		return "", contracts.Reject(contracts.CodeInvalid, "candidate check requires an exact verification binding")
	}
	if err := request.Validate(); err != nil {
		return "", err
	}
	if enrollment.Worker != nil {
		return "", contracts.Reject(contracts.CodeConflict, "verification requires an independently prepared local candidate")
	}
	if err := enrollment.Validate(time.Now().UTC()); err != nil {
		return "", err
	}
	path := contracts.CheckFixturePath
	if definition == nil {
		if check.File != "" {
			return "", contracts.Reject(contracts.CodeConflict, "verification has no approved Python CLI definition")
		}
	} else {
		pin, err := definition.Digest()
		if err != nil {
			return "", err
		}
		if check.File != definition.File || check.CheckSHA256 != pin {
			return "", contracts.Reject(contracts.CodeConflict, "verification differs from the approved Python CLI path or definition")
		}
		path = definition.File
		proposal, err := ReadAppliedProposal(ctx, root, enrollment, check.Builder)
		if err != nil {
			return "", err
		}
		if proposal.Scope.File != path || proposal.OutputSHA256 != check.SourceSHA256 ||
			proposal.CandidateRevision != check.CandidateRevision || proposal.Tree != check.TreeObjectID {
			return "", contracts.Reject(contracts.CodeConflict, "verification differs from the applied one-file proposal")
		}
	}
	result, err := Inspect(ctx, root, enrollment, check.Builder)
	if err != nil {
		return "", err
	}
	if result.Binding.EnrollmentSHA256 != check.EnrollmentSHA256 || result.Binding.BaseRevision != check.BaseRevision ||
		result.Candidate != check.CandidateRevision || result.Tree != check.TreeObjectID {
		return "", contracts.Reject(contracts.CodeConflict, "candidate verification differs from the reviewed snapshot")
	}
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	entry, err := gitOutput(ctx, result.Worktree, 512, "ls-tree", "-z", result.Candidate, "--", path)
	if err != nil || !strings.HasPrefix(string(entry), "100644 blob ") || !strings.HasSuffix(string(entry), "\t"+path+"\x00") {
		return "", contracts.WithCause(contracts.CodeConflict, "verification requires the approved regular source file", err)
	}
	data, err := gitOutput(ctx, result.Worktree, contracts.MaxCandidateCheckSource, "cat-file", "blob", result.Candidate+":"+path)
	source := string(data)
	if err != nil || contracts.SHA256(data) != check.SourceSHA256 || !contracts.ValidCandidateCheckSource(source) {
		return "", contracts.WithCause(contracts.CodeConflict, "verification requires bounded text matching the reviewed source digest", err)
	}
	return source, nil
}
