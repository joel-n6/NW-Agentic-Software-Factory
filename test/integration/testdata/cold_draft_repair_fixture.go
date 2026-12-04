package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const coldRepairBase = "def clamp_percent(value):\n    return value\n"
const coldRepairSuccessor = "def clamp_percent(value):\n    return min(100, max(0, value))\n"

var coldRepairOriginal = "def clamp_percent(value):\n    return max(0, min(100, value))\n#" + strings.Repeat("x", 8100) + "\n"

type coldDraftRepairActivities struct {
	enrollment contracts.Enrollment
	root       string
}

func (f *coldDraftRepairActivities) Advance(ctx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	c := step.Call
	digest, _ := contracts.Digest(c)
	result := contracts.DeliveryStageResult{CallSHA256: digest, Outcome: contracts.DeliveryAccepted, Candidate: c.Candidate,
		EvidenceSHA256: digest}
	builder := contracts.LaunchRef{Scope: c.Scope, Run: c.Run, StepID: "builder", AttemptID: "one", LaunchID: "public-file"}
	preimage, text, parent := coldRepairBase, coldRepairOriginal, ""
	if c.DraftRepair != nil {
		builder.StepID, builder.AttemptID = "builder-repair", "two"
		preimage, text = coldRepairOriginal, coldRepairSuccessor
		parent = c.DraftRepair.OriginalReview.CandidateRevision
	}
	if c.Stage == contracts.DeliveryBuild {
		result.Candidate = ""
	}
	if step.Action == contracts.DeliveryCheckPlan {
		if c.DraftRepair != nil {
			if _, err := os.Stat(filepath.Join(f.root, "repair-plan-ready")); err != nil {
				return contracts.DeliveryStageResult{CallSHA256: digest, Outcome: contracts.DeliveryPending}, nil
			}
		}
		return result, nil
	}
	switch c.Stage {
	case contracts.DeliveryBuild:
		if step.PlanSHA256 != digest {
			return result, errors.New("build lacks the exact fresh plan")
		}
	case contracts.DeliveryCommit:
		var prepared candidate.Result
		var err error
		if parent == "" {
			prepared, err = candidate.Prepare(ctx, f.root, f.enrollment, builder)
		} else {
			original := contracts.LaunchRef{Scope: c.Scope, Run: c.DraftRepair.OriginalRun, StepID: "builder", AttemptID: "one", LaunchID: "public-file"}
			prepared, err = candidate.PrepareDraftRepair(ctx, f.root, f.enrollment, builder, original, c.DraftRepair.OriginalReview)
		}
		if err != nil {
			return result, err
		}
		scope := candidate.ProposalScope{SchemaVersion: contracts.Version, Launch: builder, EnrollmentSHA256: prepared.Binding.EnrollmentSHA256,
			WorkspaceSHA256: prepared.WorkspaceSHA256, BaseRevision: c.BaseRevision, ParentRevision: parent, BaseTree: prepared.Tree,
			File: c.File, PreimageSHA256: contracts.SHA256([]byte(preimage))}
		applied, err := candidate.ApplyProposal(ctx, f.root, f.enrollment, builder, scope,
			candidate.ProposalArtifact{Launch: builder, Text: []byte(text), SHA256: contracts.SHA256([]byte(text)), Source: candidate.OperatorProposal})
		if err != nil {
			return result, err
		}
		result.Candidate = applied.CandidateRevision
	case contracts.DeliveryVerify:
		result.EvidenceSHA256 = fixtureVerificationDigest(c.Candidate)
	case contracts.DeliveryReview, contracts.DeliveryHandoff:
		snapshot, err := candidate.Snapshot(ctx, f.root, f.enrollment, builder, c.Candidate)
		if err != nil {
			return result, err
		}
		path, err := filepath.Rel(f.root, filepath.Join(snapshot.Directory, "candidate.bundle"))
		if err != nil {
			return result, err
		}
		bundle := contracts.Artifact{RelativePath: filepath.ToSlash(path), SHA256: snapshot.Manifest.BundleSHA256, Size: snapshot.Manifest.BundleBytes}
		result.Review = &contracts.DeliveryReviewInput{BaseRevision: c.BaseRevision, ParentRevision: parent, CandidateRevision: c.Candidate,
			Tree: snapshot.Manifest.Tree, File: c.File, BlobSHA256: contracts.SHA256([]byte(text)), VerificationSHA256: fixtureVerificationDigest(c.Candidate),
			ProposalSHA256: bundle.SHA256, ObservedSHA256: bundle.SHA256, Bundle: bundle}
		result.EvidenceSHA256, _ = contracts.Digest(result.Review)
		if c.Stage == contracts.DeliveryHandoff {
			result.Artifact = &bundle
		}
	default:
		return result, errors.New("unexpected cold repair stage")
	}
	return result, nil
}

func fixtureVerificationDigest(candidate string) string {
	return contracts.SHA256([]byte("synthetic verifier approved " + candidate))
}
