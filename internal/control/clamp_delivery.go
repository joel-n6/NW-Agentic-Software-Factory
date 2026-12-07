package control

import (
	"context"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const clampBase = "def clamp_percent(value):\n    return value\n"

type ClampProposal struct {
	Receipt    contracts.LaunchReceipt
	Artifact   *candidate.ProposalArtifact
	NoDispatch *worker.NoDispatch
}

// ClampBuilder supplies supervised native results from the receiver-held
// journal. Only the enrolled fixed public task reaches this interface.
type ClampBuilder interface {
	Proposal(context.Context, contracts.DeliveryCall, contracts.LaunchRef, string, string) (ClampProposal, error)
}

type ClampDelivery struct {
	Enrollment         contracts.Enrollment
	CandidateRoot      string
	Verifier           lima.WorkerConfig
	VerificationTarget contracts.WorkerTarget
	RecoveryOnly       bool
	Builder            ClampBuilder
	Task               *contracts.PublicFileTask
}

func deliveryLaunch(c contracts.DeliveryCall, stage string) contracts.LaunchRef {
	attempt := "one"
	if c.Attempt == 2 {
		stage += "-repair"
		attempt = "two"
	}
	launch := "clamp"
	if c.TaskSHA256 != "" {
		launch = "public-file"
	}
	return contracts.LaunchRef{Scope: c.Scope, Run: c.Run, StepID: stage, AttemptID: attempt, LaunchID: launch}
}

func (d ClampDelivery) Advance(ctx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	c := step.Call
	if d.RecoveryOnly && step.Action == contracts.DeliveryStart {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "legacy verifier enrollment permits recovery only; drain with the prior release before new work")
	}
	if d.Enrollment.Delivery != nil && d.Enrollment.Delivery.FundedPublicTask && c.Attempt != 1 {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "funded public task admits only its initial delivery attempt")
	}
	var file, digest string
	if d.Task != nil {
		file = d.Task.File
		digest, _ = contracts.Digest(*d.Task)
	}
	if c.File != file || c.TaskSHA256 != digest {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "delivery differs from the enrolled public task")
	}
	ref := deliveryLaunch(c, "builder")
	switch c.Stage {
	case contracts.DeliveryBuild:
		return d.build(ctx, step, ref)
	case contracts.DeliveryCommit:
		return d.commit(ctx, step, ref)
	case contracts.DeliveryVerify:
		return d.verify(ctx, step)
	case contracts.DeliveryReview, contracts.DeliveryHandoff:
		return d.review(ctx, step, ref)
	default:
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeInvalid, "unsupported single-file delivery stage")
	}
}

func (d ClampDelivery) file() (name, preimage string) {
	if d.Task != nil {
		return d.Task.File, d.Task.PreimageSHA256
	}
	return contracts.CheckFixturePath, contracts.SHA256([]byte(clampBase))
}

func (d ClampDelivery) proposalInput(c contracts.DeliveryCall) (file, preimage, parent string) {
	file, preimage = d.file()
	if c.DraftRepair != nil {
		review := c.DraftRepair.OriginalReview
		preimage, parent = review.BlobSHA256, review.CandidateRevision
	}
	return file, preimage, parent
}

func originalDraftBuilder(c contracts.DeliveryCall) contracts.LaunchRef {
	original := c
	original.Run, original.Attempt = c.DraftRepair.OriginalRun, 1
	return deliveryLaunch(original, "builder")
}

func (d ClampDelivery) prepareCandidate(ctx context.Context, c contracts.DeliveryCall, ref contracts.LaunchRef) (candidate.Result, error) {
	if c.DraftRepair != nil {
		if err := d.verifyDraftRepair(ctx, c); err != nil {
			return candidate.Result{}, err
		}
		return candidate.PrepareDraftRepair(ctx, d.CandidateRoot, d.Enrollment, ref, originalDraftBuilder(c), c.DraftRepair.OriginalReview)
	}
	return candidate.Prepare(ctx, d.CandidateRoot, d.Enrollment, ref)
}

func stageResult(c contracts.DeliveryCall, outcome, revision string, evidence any) contracts.DeliveryStageResult {
	result := contracts.DeliveryStageResult{Outcome: outcome, Candidate: revision}
	result.CallSHA256, _ = contracts.Digest(c)
	if evidence != nil {
		result.EvidenceSHA256, _ = contracts.Digest(evidence)
	}
	return result
}

func (d ClampDelivery) build(ctx context.Context, step contracts.DeliveryStep, ref contracts.LaunchRef) (contracts.DeliveryStageResult, error) {
	c := step.Call
	if step.Action == contracts.DeliveryCheckPlan {
		probe, ok := d.Builder.(interface {
			CheckPlan(context.Context, contracts.DeliveryCall, contracts.LaunchRef) (string, error)
		})
		if !ok {
			return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeInvalid, "public-file builder cannot inspect the private plan")
		}
		plan, err := probe.CheckPlan(ctx, c, ref)
		if err != nil {
			return contracts.DeliveryStageResult{}, err
		}
		result := stageResult(c, contracts.DeliveryPending, "", nil)
		if plan != "" {
			result.Outcome, result.EvidenceSHA256 = contracts.DeliveryAccepted, plan
		}
		return result, nil
	}
	if step.Action == contracts.DeliveryStart && !time.Now().Before(c.Deadline) {
		// Earlier Activity attempts may already have dispatched this launch.
		step.Action, step.PlanSHA256 = contracts.DeliveryObserve, ""
	}
	if step.Action == contracts.DeliveryStart {
		prepared, err := d.prepareCandidate(ctx, c, ref)
		if err != nil {
			return contracts.DeliveryStageResult{}, err
		}
		file, preimage, _ := d.proposalInput(c)
		if err := candidate.VerifyProposalPreimage(ctx, prepared, file, preimage); err != nil {
			return contracts.DeliveryStageResult{}, err
		}
	}
	p, err := d.Builder.Proposal(ctx, c, ref, step.Action, step.PlanSHA256)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	if p.NoDispatch != nil {
		outcome := contracts.DeliveryRejected
		if step.Action == contracts.DeliveryCancel {
			outcome = contracts.DeliveryStopped
		}
		return stageResult(c, outcome, "", p.NoDispatch), nil
	}
	if p.Receipt.LeaseOccupied {
		return stageResult(c, contracts.DeliveryPending, "", nil), nil
	}
	outcome := contracts.DeliveryRejected
	switch {
	case p.Receipt.State == contracts.LaunchStopped:
		outcome = contracts.DeliveryStopped
	case p.Artifact != nil:
		if c.Attempt == 2 {
			prior, err := d.previousProposalDigest(ctx, c)
			if err != nil {
				return contracts.DeliveryStageResult{}, err
			}
			reason := ""
			if p.Artifact.SHA256 == prior {
				reason = "unchanged_repair"
			} else if _, base := d.file(); c.DraftRepair != nil && p.Artifact.SHA256 == base {
				reason = "repair_removed_enrolled_change"
			}
			if reason != "" {
				return stageResult(c, contracts.DeliveryRejected, "", struct {
					Reason               string                  `json:"reason"`
					PreviousOutputSHA256 string                  `json:"previous_output_sha256"`
					Launch               contracts.LaunchReceipt `json:"launch"`
				}{reason, prior, p.Receipt}), nil
			}
		}
		outcome = contracts.DeliveryAccepted
	}
	return stageResult(c, outcome, "", p.Receipt), nil
}

func (d ClampDelivery) previousProposalDigest(ctx context.Context, c contracts.DeliveryCall) (string, error) {
	if c.DraftRepair != nil {
		return c.DraftRepair.OriginalReview.BlobSHA256, nil
	}
	previous := c
	previous.Attempt = 1
	prior, err := d.readProposal(ctx, c, deliveryLaunch(previous, "builder"))
	return prior.OutputSHA256, err
}

func (d ClampDelivery) commit(ctx context.Context, step contracts.DeliveryStep, ref contracts.LaunchRef) (contracts.DeliveryStageResult, error) {
	c := step.Call
	builder, err := d.Builder.Proposal(ctx, c, ref, contracts.DeliveryObserve, "")
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	proof, _ := contracts.Digest(builder.Receipt)
	if builder.Artifact == nil || proof != c.Predecessor {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "proposal differs from the scheduled build result")
	}
	file, preimage, parent := d.proposalInput(c)
	proposal, err := candidate.ReadAppliedProposal(ctx, d.CandidateRoot, d.Enrollment, ref)
	if err == nil {
		if proposal.Scope.File != file || proposal.Scope.BaseRevision != c.BaseRevision || proposal.Scope.ParentRevision != parent ||
			proposal.OutputSHA256 != builder.Artifact.SHA256 || proposal.Scope.PreimageSHA256 != preimage || proposal.OutputSource != candidate.WorkerProposal {
			return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "applied commit differs from the approved native proposal")
		}
		return stageResult(c, contracts.DeliveryAccepted, proposal.CandidateRevision, proposal), nil
	}
	if step.Action != contracts.DeliveryStart {
		return contracts.DeliveryStageResult{}, err
	}
	if !time.Now().Before(c.Deadline) {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeExpired, "cannot start an expired candidate write")
	}
	prepared, err := d.prepareCandidate(ctx, c, ref)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	scope := candidate.ProposalScope{SchemaVersion: contracts.Version, Launch: ref,
		EnrollmentSHA256: prepared.Binding.EnrollmentSHA256, BaseRevision: c.BaseRevision, ParentRevision: parent,
		WorkspaceSHA256: prepared.WorkspaceSHA256, BaseTree: prepared.Tree,
		File: file, PreimageSHA256: preimage}
	proposal, err = candidate.ApplyProposal(ctx, d.CandidateRoot, d.Enrollment, ref, scope, *builder.Artifact)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	return stageResult(c, contracts.DeliveryAccepted, proposal.CandidateRevision, proposal), nil
}

func clampCheck(p candidate.ProposalReceipt) contracts.CandidateCheck {
	return contracts.CandidateCheck{Builder: p.Scope.Launch, EnrollmentSHA256: p.Scope.EnrollmentSHA256,
		BaseRevision: p.Scope.BaseRevision, CandidateRevision: p.CandidateRevision, TreeObjectID: p.Tree,
		SourceSHA256: p.OutputSHA256, CheckSHA256: lima.CandidateCheckSHA256()}
}

func (d ClampDelivery) candidateCheck(p candidate.ProposalReceipt) contracts.CandidateCheck {
	check := clampCheck(p)
	if d.Task != nil {
		check.File, check.CheckSHA256 = d.Task.File, d.Task.CheckSHA256
	}
	return check
}

func (d ClampDelivery) verifier() worker.Service {
	return worker.Service{Root: d.Verifier.StateRoot, Runner: d.Verifier.Runner(),
		CapacitySHA256: d.VerificationTarget.CapacitySHA256}
}

func (d ClampDelivery) readProposal(ctx context.Context, c contracts.DeliveryCall, ref contracts.LaunchRef) (candidate.ProposalReceipt, error) {
	p, err := candidate.ReadAppliedProposal(ctx, d.CandidateRoot, d.Enrollment, ref)
	if err != nil {
		return p, err
	}
	return p, d.checkProposal(c, p)
}

func (d ClampDelivery) checkProposal(c contracts.DeliveryCall, p candidate.ProposalReceipt) error {
	file, preimage, parent := d.proposalInput(c)
	if p.CandidateRevision != c.Candidate || p.Scope.BaseRevision != c.BaseRevision || p.Scope.ParentRevision != parent ||
		p.Scope.File != file || p.Scope.PreimageSHA256 != preimage ||
		p.OutputSource != candidate.WorkerProposal {
		return contracts.Reject(contracts.CodeConflict, "candidate differs from this scoped supervised commit")
	}
	return nil
}

func (d ClampDelivery) verificationRequest(c contracts.DeliveryCall, p candidate.ProposalReceipt) (contracts.LaunchRequest, error) {
	if err := d.checkProposal(c, p); err != nil {
		return contracts.LaunchRequest{}, err
	}
	digest, _ := contracts.Digest(p)
	if digest != c.Predecessor {
		return contracts.LaunchRequest{}, contracts.Reject(contracts.CodeConflict, "candidate commit receipt changed before verification")
	}
	check := d.candidateCheck(p)
	verifyRef := deliveryLaunch(c, "verifier")
	target := d.VerificationTarget
	return contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: verifyRef, Kind: contracts.KindFixture, IssuedAt: c.IssuedAt,
		Deadline: c.Deadline, RunnerID: target.RunnerID, BootID: target.BootID, OutputLimit: 4096,
		Verification: &check, PolicySHA256: policy.Digest(),
	}, nil
}

func (d ClampDelivery) verify(ctx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	c := step.Call
	proposal, err := candidate.ReadAppliedProposal(ctx, d.CandidateRoot, d.Enrollment, deliveryLaunch(c, "builder"))
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	request, err := d.verificationRequest(c, proposal)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	verifyRef, target := request.Ref, d.VerificationTarget
	service := d.verifier()
	if step.Action == contracts.DeliveryCancel || step.Action == contracts.DeliveryObserve && !time.Now().Before(c.Deadline) {
		digest, _ := contracts.Digest(c)
		proof, err := service.FenceNoDispatch(ctx, worker.NoDispatch{Ref: verifyRef, CallSHA256: digest, JournalID: target.JournalID})
		if err != nil {
			return contracts.DeliveryStageResult{}, err
		}
		if proof != nil {
			outcome := contracts.DeliveryRejected
			if step.Action == contracts.DeliveryCancel {
				outcome = contracts.DeliveryStopped
			}
			return stageResult(c, outcome, c.Candidate, proof), nil
		}
	}
	var r contracts.LaunchReceipt
	switch step.Action {
	case contracts.DeliveryStart:
		runner := d.Verifier.Runner()
		service.Runner = runner
		var facts policy.Facts
		service.Prepare = func(ctx context.Context, request contracts.LaunchRequest) error {
			source, err := candidate.VerificationInputFor(ctx, d.CandidateRoot, d.Enrollment, request, d.Verifier.PythonCheck)
			if err != nil {
				return err
			}
			identity, err := runner.Identity(ctx)
			if err != nil {
				return err
			}
			facts, err = launchpolicy.InspectVerificationFor(request, identity, time.Now().UTC(), runner.ExpectedCandidateCheckSHA256())
			runner.VerificationSource = source
			return err
		}
		service.Authorize = func(ctx context.Context, _ contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
			// The checked enrollment selects the verifier for this candidate.
			grantID := "approved-clamp-verifier"
			if d.Task != nil {
				grantID = "approved-public-file-verifier"
			}
			return launchpolicy.AuthorizeFacts(ctx, policy.Grant{SchemaVersion: policy.Version,
				GrantID: grantID, Binding: facts.Binding, Effect: facts.Effect,
				NotBefore: c.IssuedAt, ExpiresAt: c.Deadline, MaxOutputBytes: 4096}, facts)
		}
		r, err = service.Start(ctx, request)
	case contracts.DeliveryObserve:
		r, err = service.Observe(ctx, verifyRef)
	case contracts.DeliveryCancel:
		r, err = service.Stop(ctx, verifyRef)
	}
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	invocation, err := request.Invocation()
	if err != nil || r.Ref != verifyRef || r.RequestDigest != invocation.RequestDigest {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "verification readback differs from its scheduled launch")
	}
	if r.LeaseOccupied {
		return stageResult(c, contracts.DeliveryPending, "", nil), nil
	}
	if r.State == contracts.LaunchStopped && r.Observation != nil && r.Observation.StopProof.Complete() {
		return stageResult(c, contracts.DeliveryStopped, c.Candidate, r), nil
	}
	result, err := verifiedCheck(r, *request.Verification)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	outcome := contracts.DeliveryRejected
	if result.Verdict == "passed" {
		outcome = contracts.DeliveryAccepted
	}
	stage := stageResult(c, outcome, c.Candidate, r)
	stage.FailureReason = result.FailureReason
	return stage, nil
}

func verifiedCheck(r contracts.LaunchReceipt, check contracts.CandidateCheck) (contracts.CandidateCheckResult, error) {
	return verifiedCheckForPolicy(r, check, policy.Digest())
}

func verifiedCheckForPolicy(r contracts.LaunchReceipt, check contracts.CandidateCheck, policySHA256 string) (contracts.CandidateCheckResult, error) {
	digest, _ := contracts.Digest(check)
	o := r.Observation
	if r.LeaseOccupied || r.State != contracts.LaunchExited || r.Authorization == nil ||
		r.Authorization.Validate(r.RequestDigest, policySHA256) != nil || o == nil || !o.StopProof.Complete() ||
		o.Verification == nil || o.Verification.BindingSHA256 != digest ||
		!contracts.IsDigest(o.Verification.ObservedSHA256) || o.Verification.ObservedSHA256 != o.Output.StdoutSHA256 ||
		o.Output.Truncated || o.ExitCode == nil || *o.ExitCode != 0 {
		return contracts.CandidateCheckResult{}, contracts.Reject(contracts.CodeUnknown, "candidate check has no terminal observed verification verdict")
	}
	return *o.Verification, nil
}

func (d ClampDelivery) review(ctx context.Context, step contracts.DeliveryStep, ref contracts.LaunchRef) (contracts.DeliveryStageResult, error) {
	c := step.Call
	if c.DraftRepair != nil {
		if err := d.verifyDraftRepair(ctx, c); err != nil {
			return contracts.DeliveryStageResult{}, err
		}
	}
	p, err := d.readProposal(ctx, c, ref)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	verified, err := d.verifier().Observe(ctx, deliveryLaunch(c, "verifier"))
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	proof, err := verifiedCheck(verified, d.candidateCheck(p))
	if err != nil || proof.Verdict != "passed" {
		return contracts.DeliveryStageResult{}, contracts.WithCause(contracts.CodeConflict, "review requires the exact passing candidate check", err)
	}
	verifierDigest, _ := contracts.Digest(verified)
	var snapshot candidate.SnapshotResult
	if c.Stage == contracts.DeliveryReview && verifierDigest != c.Predecessor {
		return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "review received a different verifier result")
	}
	if c.Stage == contracts.DeliveryReview && step.Action == contracts.DeliveryStart && time.Now().Before(c.Deadline) {
		snapshot, err = candidate.Snapshot(ctx, d.CandidateRoot, d.Enrollment, ref, c.Candidate)
	} else {
		snapshot, err = candidate.ReadSnapshot(ctx, d.CandidateRoot, d.Enrollment, ref, c.Candidate)
	}
	if err != nil || snapshot.Manifest.Tree != p.Tree || snapshot.Manifest.Revision != p.CandidateRevision {
		return contracts.DeliveryStageResult{}, contracts.WithCause(contracts.CodeConflict, "restored review tree differs from verified candidate", err)
	}
	root, err := filepath.EvalSymlinks(d.CandidateRoot)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	path, err := filepath.Rel(root, filepath.Join(snapshot.Directory, "candidate.bundle"))
	if err != nil || !filepath.IsLocal(path) {
		return contracts.DeliveryStageResult{}, contracts.WithCause(contracts.CodeConflict, "verified artifact is outside the managed candidate root", err)
	}
	proposalDigest, _ := contracts.Digest(p)
	view := contracts.DeliveryReviewInput{BaseRevision: c.BaseRevision, CandidateRevision: c.Candidate, ParentRevision: p.Scope.ParentRevision,
		Tree: p.Tree, File: p.Scope.File, BlobSHA256: p.OutputSHA256,
		ProposalSHA256: proposalDigest, VerificationSHA256: verifierDigest, ObservedSHA256: proof.ObservedSHA256,
		Bundle: contracts.Artifact{RelativePath: path, Size: snapshot.Manifest.BundleBytes, SHA256: snapshot.Manifest.BundleSHA256}}
	result := stageResult(c, contracts.DeliveryAccepted, c.Candidate, view)
	result.Review = &view
	if c.Stage == contracts.DeliveryHandoff {
		if result.EvidenceSHA256 != c.Predecessor {
			return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "handoff differs from the approved review")
		}
		result.Artifact = &view.Bundle
	}
	return result, nil
}
