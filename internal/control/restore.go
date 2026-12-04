package control

import (
	"context"
	"path/filepath"
	"reflect"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/converter"
)

// ValidateRestoreRoute requires the additional snapshot store only for delivery.
func ValidateRestoreRoute(e contracts.Enrollment, m contracts.Manifest, candidateRoot string) error {
	if err := m.Validate(e, m.IssuedAt); err != nil {
		return err
	}
	if m.DeliverCandidate && !filepath.IsAbs(candidateRoot) {
		return contracts.Reject(contracts.CodeInvalid, "delivery restore-check requires an absolute --candidate-root")
	}
	if !m.DeliverCandidate && candidateRoot != "" {
		return contracts.Reject(contracts.CodeInvalid, "--candidate-root is only used for a delivery restore-check")
	}
	return nil
}

// CheckRestore reads persisted history and local evidence without polling any
// task queue. Keep effectful workers stopped until all expected runs reconcile.
func (c *Controller) CheckRestore(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, saved contracts.Admission, candidateRoot string) (contracts.Admission, error) {
	return c.checkRestore(ctx, r, m, saved, candidateRoot, nil)
}

// WithReviewedHandoff runs use against a freshly restored bare Git repository
// after checking the completed delivery, owner decision and exact file change.
func (c *Controller) WithReviewedHandoff(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, saved contracts.Admission,
	candidateRoot string, use func(ctx context.Context, objectDirectory, objectFormat string) error) error {
	if !m.DeliverCandidate || use == nil {
		return contracts.Reject(contracts.CodeInvalid, "a completed delivery and candidate consumer are required")
	}
	_, err := c.checkRestore(ctx, r, m, saved, candidateRoot, func(ctx context.Context, restored candidate.ReviewedCandidate) error {
		return use(ctx, restored.ObjectDirectory, restored.ObjectFormat)
	})
	return err
}

func (c *Controller) checkRestore(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, saved contracts.Admission, candidateRoot string,
	use func(context.Context, candidate.ReviewedCandidate) error) (contracts.Admission, error) {
	if err := ValidateRestoreRoute(c.enrollment, m, candidateRoot); err != nil {
		return saved, err
	}
	if err := c.checkReceipt(r, false); err != nil {
		return saved, err
	}
	digest, err := contracts.Digest(m)
	if err != nil || !matchesAdmission(m, saved, digest) || saved.Run.RunID == "" || saved.State != "SUCCEEDED" ||
		saved.Artifact == nil || saved.Reason != "" || (saved.Delivery != nil) != m.DeliverCandidate || (saved.Process != nil) != m.ExecuteWorker {
		return saved, contracts.Reject(contracts.CodeConflict, "restore checkpoint requires the exact successful admission")
	}
	if _, err := c.verifyEnrollment(ctx, r); err != nil {
		return saved, err
	}
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	want := contracts.FixtureInput{Enrollment: c.enrollment, Manifest: m, RequestDigest: digest, InstallationID: c.installationID(), DraftRepair: saved.DraftRepair}
	name := workflows.FixtureWorkflow
	if m.ExecuteWorker {
		want.Admission = &parent
		name = workflows.ProcessFixtureWorkflow
	} else if m.DeliverCandidate {
		want.Admission = &parent
		name = workflows.DeliveryWorkflow
	}
	var child contracts.FixtureInput
	if err := c.firstInput(ctx, saved.Run.WorkflowID, saved.Run.RunID, name, &child, parent); err != nil {
		return saved, err
	}
	gotDigest, err := contracts.Digest(child)
	wantDigest, _ := contracts.Digest(want)
	if err != nil || gotDigest != wantDigest {
		return saved, contracts.Reject(contracts.CodeConflict, "restored child has different admitted input")
	}
	if repair := saved.DraftRepair; repair != nil {
		if err := repair.ValidateInput(c.enrollment, m, digest); err != nil {
			return saved, err
		}
		if err := c.restoreOriginalHandoff(ctx, r, m, parent, *repair, candidateRoot); err != nil {
			return saved, err
		}
	}
	result, err := c.completedChildResult(ctx, parent, saved.Run)
	if err != nil {
		return saved, err
	}
	var artifact contracts.Artifact
	dc := converter.GetDefaultDataConverter()
	if m.DeliverCandidate {
		var outcome contracts.DeliveryResult
		err = dc.FromPayloads(result, &outcome)
		if err != nil || outcome.Evidence == nil || outcome.Progress.State != "SUCCEEDED" ||
			outcome.Progress.Validate(want, saved.Run) != nil || !reflect.DeepEqual(saved.Delivery, &outcome.Progress) {
			return saved, contracts.Reject(contracts.CodeConflict, "restored delivery result differs from the checkpoint")
		}
		artifact = *outcome.Evidence
	} else if m.ExecuteWorker {
		var outcome contracts.ProcessResult
		err = dc.FromPayloads(result, &outcome)
		if err != nil || outcome.Artifact == nil || outcome.Progress.State != "SUCCEEDED" ||
			outcome.Progress.Validate(want, saved.Run) != nil || !reflect.DeepEqual(saved.Process, &outcome.Progress) {
			return saved, contracts.Reject(contracts.CodeConflict, "restored worker result differs from the checkpoint")
		}
		artifact = *outcome.Artifact
	} else if err := dc.FromPayloads(result, &artifact); err != nil {
		return saved, contracts.WithCause(contracts.CodeConflict, "restored fixture result is invalid", err)
	}
	if artifact != *saved.Artifact {
		return saved, contracts.Reject(contracts.CodeConflict, "restored artifact differs from the checkpoint")
	}
	if _, err := c.readEvidence(ctx, m, saved); err != nil {
		return saved, err
	}
	if saved.Delivery != nil {
		approval := saved.Delivery.Call.Decision
		if approval == nil || approval.Action != contracts.DeliveryApprove {
			return saved, contracts.Reject(contracts.CodeConflict, "restored handoff has no accepted approval decision")
		}
		if err := (evidence.Store{Root: c.enrollment.EvidenceRoot}).VerifyReview(ctx, saved, *approval); err != nil {
			return saved, err
		}
		if err := verifyRestoredDeliveryBundle(ctx, c.enrollment, candidateRoot, *saved.Delivery, use); err != nil {
			return saved, err
		}
	}
	return saved, nil
}

// Reconstruct the first handoff from its recorded completion. No live poller or
// GitHub access is available during a cold restore.
func (c *Controller) restoreOriginalHandoff(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest,
	parent contracts.RunRef, repair contracts.DraftRepair, candidateRoot string) error {
	payloads, err := c.completedChildResult(ctx, parent, repair.OriginalRun)
	if err != nil {
		return err
	}
	var first contracts.DeliveryResult
	if err := converter.GetDefaultDataConverter().FromPayloads(payloads, &first); err != nil {
		return contracts.WithCause(contracts.CodeConflict, "cannot read the original delivery completion", err)
	}
	original := contracts.Admission{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, AttemptID: contracts.DeliveryAttemptID,
		Run: repair.OriginalRun, RequestDigest: repair.OriginalRequestSHA256, State: first.Progress.State,
		Artifact: first.Evidence, Delivery: &first.Progress}
	if err := repair.CheckOriginal(original); err != nil {
		return err
	}
	// The original bundle is part of the repaired lineage. Use the same
	// trusted Git verification as the successor without exposing its objects.
	_, err = c.checkRestore(ctx, r, m, original, candidateRoot, verifyOnly)
	return err
}

func (c *Controller) completedChildResult(ctx context.Context, parent, child contracts.RunRef) (*commonpb.Payloads, error) {
	closed := c.client.GetWorkflowHistory(ctx, child.WorkflowID, child.RunID, false, enums.HISTORY_EVENT_FILTER_TYPE_CLOSE_EVENT)
	if !closed.HasNext() {
		return nil, contracts.Reject(contracts.CodeMissingLineage, "restored child has no recorded close")
	}
	event, err := closed.Next()
	if err != nil {
		return nil, lineageError(err)
	}
	result := event.GetWorkflowExecutionCompletedEventAttributes().GetResult()
	if result == nil {
		return nil, contracts.Reject(contracts.CodeMissingLineage, "restored child has no successful result")
	}
	if err := c.checkParentCompletion(ctx, parent, child, result); err != nil {
		return nil, err
	}
	return result, nil
}

func verifyRestoredDeliveryBundle(ctx context.Context, enrollment contracts.Enrollment, root string, progress contracts.DeliveryProgress,
	use func(context.Context, candidate.ReviewedCandidate) error) error {
	call := progress.Call
	view := progress.Receipt.Review
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "restored candidate root is unavailable", err)
	}
	ref := deliveryLaunch(call, "builder")
	if use != nil || view.ParentRevision != "" {
		if use == nil {
			use = verifyOnly
		}
		return candidate.WithReviewedCandidate(ctx, canonical, enrollment, ref, *view, use)
	}
	snapshot, err := candidate.InspectSnapshot(ctx, canonical, enrollment, ref, call.Candidate, view.Bundle.SHA256)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(canonical, filepath.Join(snapshot.Directory, "candidate.bundle"))
	if err != nil || !filepath.IsLocal(relative) || filepath.ToSlash(relative) != view.Bundle.RelativePath ||
		snapshot.Manifest.Revision != view.CandidateRevision || snapshot.Manifest.Tree != view.Tree ||
		snapshot.Manifest.BundleSHA256 != view.Bundle.SHA256 || snapshot.Manifest.BundleBytes != view.Bundle.Size {
		return contracts.Reject(contracts.CodeConflict, "restored Git snapshot differs from the reviewed delivery bundle")
	}
	return nil
}

func verifyOnly(context.Context, candidate.ReviewedCandidate) error { return nil }

func (c *Controller) checkParentCompletion(ctx context.Context, parent, child contracts.RunRef, result *commonpb.Payloads) error {
	history := c.client.GetWorkflowHistory(ctx, parent.WorkflowID, parent.RunID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for history.HasNext() {
		event, err := history.Next()
		if err != nil {
			return lineageError(err)
		}
		completed := event.GetChildWorkflowExecutionCompletedEventAttributes()
		ref := completed.GetWorkflowExecution()
		if ref.GetWorkflowId() == child.WorkflowID && ref.GetRunId() == child.RunID {
			if !result.Equal(completed.GetResult()) {
				return contracts.Reject(contracts.CodeConflict, "restored parent and child disagree on the result")
			}
			return nil
		}
	}
	return contracts.Reject(contracts.CodeMissingLineage, "restored parent has no completion for the saved child")
}
