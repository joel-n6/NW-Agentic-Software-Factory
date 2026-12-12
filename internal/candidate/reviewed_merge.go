package candidate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const reviewedMergeHeaderLimit = 64 << 10

type ReviewedMerge struct {
	Repository   string
	Bundle       string
	BundleSHA256 string
	Base         string
	Candidate    string
	Merge        string
	Strategy     string
}

type ReviewedMergeProof struct {
	SchemaVersion int    `json:"schema_version"`
	Base          string `json:"base_revision"`
	Candidate     string `json:"candidate_revision"`
	Merge         string `json:"merge_revision"`
	Tree          string `json:"tree_object_id"`
	BundleSHA256  string `json:"bundle_sha256"`
	ObjectFormat  string `json:"object_format"`
	Strategy      string `json:"strategy,omitempty"`
}

// VerifyReviewedMerge links a reviewed Git bundle to the exact objects of an
// independently observed merge. It writes only within a private temporary
// directory. GitHub authorization and artifact provenance are separate checks.
func VerifyReviewedMerge(ctx context.Context, input ReviewedMerge) (proof ReviewedMergeProof, resultErr error) {
	ctx, stop := context.WithTimeout(ctx, workspaceTimeout)
	defer stop()
	ctx = context.WithValue(ctx, installedGitKey{}, installedGitOptions{cancelProcessGroup: true})
	defer func() {
		// The temporary store and bundle directory have closed by this point.
		if resultErr == nil && ctx.Err() != nil {
			proof, resultErr = ReviewedMergeProof{}, ctx.Err()
		}
		switch {
		case errors.Is(resultErr, context.Canceled):
			resultErr = contracts.WithCause(contracts.CodeCanceled, "reviewed merge verification was canceled", resultErr)
		case errors.Is(resultErr, context.DeadlineExceeded):
			resultErr = contracts.WithCause(contracts.CodeExpired, "reviewed merge verification deadline elapsed", resultErr)
		}
	}()
	if input.Strategy != "" && input.Strategy != "merge" && input.Strategy != "squash" {
		return ReviewedMergeProof{}, contracts.Reject(contracts.CodeInvalid, "reviewed bundle verification supports merge commits and squash commits")
	}
	if !filepath.IsAbs(input.Bundle) || !contracts.IsDigest(input.BundleSHA256) ||
		!objectID(input.Base) || !objectID(input.Candidate) || !objectID(input.Merge) ||
		input.Base == input.Candidate || input.Base == input.Merge || input.Candidate == input.Merge {
		return ReviewedMergeProof{}, contracts.Reject(contracts.CodeInvalid, "merge verification requires a private bundle digest and distinct full commit IDs")
	}
	source, err := gitWorktreeRoot(ctx, input.Repository)
	if err != nil {
		return ReviewedMergeProof{}, err
	}
	repo, err := gitRepoIdentity(ctx, source)
	if err != nil {
		return ReviewedMergeProof{}, err
	}
	if err := verifyCommitSize(ctx, source, input.Merge, maxRepositoryBytes); err != nil {
		return ReviewedMergeProof{}, err
	}
	dir, _, err := openRoot(filepath.Dir(input.Bundle))
	if err != nil {
		return ReviewedMergeProof{}, err
	}
	defer dir.Close()
	b := binding{BaseRevision: input.Base, ObjectFormat: repo.format}
	bundle, err := verifyBundle(ctx, dir, filepath.Base(input.Bundle), b, input.Candidate, input.BundleSHA256,
		func(ctx context.Context, restoredRepo string, snapshot SnapshotManifest) error {
			return verifyMergeObject(ctx, repo.path, restoredRepo, input, snapshot.Tree)
		})
	if err != nil {
		return ReviewedMergeProof{}, err
	}
	return ReviewedMergeProof{SchemaVersion: contracts.Version, Base: input.Base, Candidate: input.Candidate,
		Merge: input.Merge, Tree: bundle.Tree, BundleSHA256: bundle.BundleSHA256, ObjectFormat: repo.format, Strategy: input.Strategy}, nil
}

func verifyMergeObject(ctx context.Context, source, restored string, input ReviewedMerge, tree string) error {
	raw, err := os.CreateTemp(restored, "reviewed-merge-")
	if err != nil {
		return storageError("cannot stage the exact merge commit object", err)
	}
	defer raw.Close()
	err = runGit(ctx, source, nil, &boundedWriter{target: raw, remaining: maxRepositoryBytes},
		"cat-file", "commit", input.Merge)
	if err != nil {
		return storageError("cannot read the exact merge commit object", err)
	}
	if _, err := raw.Seek(0, io.SeekStart); err != nil {
		return storageError("cannot rewind the exact merge commit object", err)
	}
	var hashed bytes.Buffer
	err = runGit(ctx, restored, raw, &boundedWriter{target: &hashed, remaining: 4096},
		"hash-object", "-t", "commit", "--stdin")
	if err != nil || hashed.String() != input.Merge+"\n" {
		return contracts.WithCause(contracts.CodeConflict, "read merge object differs from the selected commit ID", err)
	}

	// Read the raw headers. History traversal can apply grafts or shallow
	// boundaries when presenting a commit's parents.
	prefix, err := io.ReadAll(io.NewSectionReader(raw, 0, reviewedMergeHeaderLimit))
	if err != nil {
		return storageError("cannot read the exact merge commit headers", err)
	}
	header, _, ok := bytes.Cut(prefix, []byte("\n\n"))
	if !ok {
		return contracts.Reject(contracts.CodeConflict, "merge commit headers exceed the reviewed limit or are malformed")
	}
	lines := strings.Split(string(header), "\n")
	if len(lines) < 2 || lines[1] != "parent "+input.Base {
		return contracts.Reject(contracts.CodeConflict, "integration commit must have the enrolled base as first parent")
	}
	next := 2
	if input.Strategy != "squash" {
		if len(lines) < 3 || lines[2] != "parent "+input.Candidate {
			return contracts.Reject(contracts.CodeConflict, "merge commit must have the reviewed candidate as second parent")
		}
		next++
	}
	for _, line := range lines[next:] {
		if strings.HasPrefix(line, "parent ") || strings.HasPrefix(line, "tree ") {
			return contracts.Reject(contracts.CodeConflict, "integration commit has an unexpected parent or tree header")
		}
	}
	if lines[0] != "tree "+tree {
		return contracts.Reject(contracts.CodeConflict, "merge tree differs from the reviewed bundle tree")
	}
	return nil
}
