package candidate

import (
	"context"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewedCandidate contains the checked file versions and their temporary
// Git object store, which is valid only during the consumer callback.
type ReviewedCandidate struct {
	ObjectDirectory string
	ObjectFormat    string
	Before          string
	After           string
}

// InspectReviewSource reads the original and proposed file from the same
// private Git database used to verify the retained review bundle.
func InspectReviewSource(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput) (before, after string, err error) {
	return readReviewedCandidate(ctx, root, e, ref, view, nil)
}

// WithReviewedCandidate gives a trusted consumer the verified source and bare
// Git object store from the same restore. The direct parent, single changed
// file, blob bytes and tree must all match the review. The temporary object
// store is removed when use returns.
func WithReviewedCandidate(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput,
	use func(context.Context, ReviewedCandidate) error) error {
	if use == nil {
		return contracts.Reject(contracts.CodeInvalid, "a reviewed candidate consumer is required")
	}
	ctx = context.WithValue(ctx, installedGitKey{}, installedGitOptions{})
	_, _, err := readReviewedCandidate(ctx, root, e, ref, view, use)
	return err
}

func readReviewedCandidate(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput,
	use func(context.Context, ReviewedCandidate) error) (before, after string, err error) {
	if !objectID(view.BaseRevision) || !objectID(view.CandidateRevision) || !objectID(view.Tree) ||
		(view.ParentRevision != "" && (!objectID(view.ParentRevision) || view.ParentRevision == view.BaseRevision)) ||
		!contracts.ValidProposalPath(view.File) || !contracts.IsDigest(view.BlobSHA256) ||
		!contracts.IsDigest(view.Bundle.SHA256) || view.Bundle.Size <= 0 || view.Bundle.Size > maxRepositoryBytes {
		return "", "", contracts.Reject(contracts.CodeInvalid, "review source requires exact Git and bundle identities")
	}
	key, err := contracts.Digest(ref)
	if err != nil {
		return "", "", err
	}
	expectedPath := filepath.Join(key, snapshotName(view.CandidateRevision), "candidate.bundle")
	if view.BaseRevision != e.BaseRevision || view.BaseRevision == view.CandidateRevision || view.Bundle.RelativePath != expectedPath {
		return "", "", contracts.Reject(contracts.CodeConflict, "review source differs from the enrolled snapshot path or base")
	}
	consumerContext := ctx
	ctx = context.WithValue(ctx, gitProcessGroupKey{}, true)
	_, err = readSnapshot(ctx, root, e, ref, view.CandidateRevision, view.Bundle.SHA256, false, func(ctx context.Context, repo string, actual SnapshotManifest) error {
		if actual.Binding.BaseRevision != view.BaseRevision || actual.Binding.ParentRevision != view.ParentRevision || actual.Revision != view.CandidateRevision ||
			actual.Tree != view.Tree || actual.BundleBytes != view.Bundle.Size || actual.BundleSHA256 != view.Bundle.SHA256 {
			return contracts.Reject(contracts.CodeConflict, "restored bundle differs from the reviewed candidate")
		}
		if err := verifyProposalLineage(ctx, repo, view.BaseRevision, view.ParentRevision, view.CandidateRevision, view.File); err != nil {
			return err
		}
		baseBlob, err := readRegularProposalBlob(ctx, repo, view.BaseRevision, view.File)
		if err != nil {
			return err
		}
		candidateBlob, err := readProposalBlob(ctx, repo, view.CandidateRevision, view.File, view.BlobSHA256)
		if err != nil {
			return err
		}
		before, after = string(baseBlob), string(candidateBlob)
		if use != nil {
			// The Git restore has its own timeout. The consumer keeps the
			// caller's deadline while this verified object store is open.
			return use(consumerContext, ReviewedCandidate{ObjectDirectory: repo, ObjectFormat: actual.Binding.ObjectFormat,
				Before: before, After: after})
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return before, after, nil
}
