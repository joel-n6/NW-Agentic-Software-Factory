package candidate

import (
	"context"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// InspectReviewSource reads the original and proposed file from the same
// private Git database used to verify the retained review bundle.
func InspectReviewSource(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput) (before, after string, err error) {
	return readReviewedCandidate(ctx, root, e, ref, view, nil)
}

// WithReviewedCandidate makes the bare Git object store available to a trusted
// publisher only while this exact bundle is restored. The direct parent, single
// changed file, blob bytes and tree must all match the review. The temporary
// object store is removed when use returns.
func WithReviewedCandidate(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput,
	use func(ctx context.Context, objectDirectory, objectFormat string) error) error {
	if use == nil {
		return contracts.Reject(contracts.CodeInvalid, "a reviewed candidate consumer is required")
	}
	ctx = context.WithValue(ctx, installedGitKey{}, installedGitOptions{})
	_, _, err := readReviewedCandidate(ctx, root, e, ref, view, use)
	return err
}

func readReviewedCandidate(ctx context.Context, root string, e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput,
	use func(context.Context, string, string) error) (before, after string, err error) {
	if !objectID(view.BaseRevision) || !objectID(view.CandidateRevision) || !objectID(view.Tree) ||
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
	_, err = readSnapshot(ctx, root, e, ref, view.CandidateRevision, false, func(ctx context.Context, repo string, actual SnapshotManifest) error {
		if actual.Binding.BaseRevision != view.BaseRevision || actual.Revision != view.CandidateRevision ||
			actual.Tree != view.Tree || actual.BundleBytes != view.Bundle.Size || actual.BundleSHA256 != view.Bundle.SHA256 {
			return contracts.Reject(contracts.CodeConflict, "restored bundle differs from the reviewed candidate")
		}
		if err := verifySingleReviewedChange(ctx, repo, view); err != nil {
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
			return use(consumerContext, repo, actual.Binding.ObjectFormat)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return before, after, nil
}

func verifySingleReviewedChange(ctx context.Context, repo string, view contracts.DeliveryReviewInput) error {
	if matches, err := matchesProposalParent(ctx, repo, view.BaseRevision, view.CandidateRevision); err != nil || !matches {
		return contracts.WithCause(contracts.CodeConflict, "candidate differs from the direct reviewed parent", err)
	}
	if matches, err := matchesProposalChangedFile(ctx, repo, view.BaseRevision, view.CandidateRevision, view.File); err != nil || !matches {
		return contracts.WithCause(contracts.CodeConflict, "candidate differs from its single reviewed file change", err)
	}
	return nil
}
