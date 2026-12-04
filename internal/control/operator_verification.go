package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// OperatorVerificationRejection corroborates a rejected stage with the exact
// retained evidence for a failed or stopped launch, or a pre-dispatch fence.
func (c *Controller) OperatorVerificationRejection(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidence string, cfg ClampDeliveryConfig, unstarted bool) (contracts.Admission, error) {
	var empty contracts.Admission
	digest, err := contracts.Digest(cfg)
	if err != nil || !m.DeliverCandidate || c.enrollment.Delivery == nil || digest != c.enrollment.Delivery.ConfigSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "verifier lookup requires the enrolled delivery configuration")
	}
	admission, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	if err := admission.CheckVerificationRejection(evidence); err != nil {
		return empty, err
	}
	call := admission.Delivery.Call
	service := worker.Service{Root: cfg.Verifier.StateRoot}
	if unstarted {
		proof, err := service.StoredNoDispatch(ctx, worker.NoDispatch{Ref: deliveryLaunch(call, "verifier"),
			CallSHA256: admission.Delivery.Receipt.CallSHA256, JournalID: cfg.VerifierTarget.JournalID})
		if err != nil {
			return empty, err
		}
		if actual, err := contracts.Digest(proof); err != nil || actual != evidence {
			return empty, contracts.Reject(contracts.CodeConflict, "pre-dispatch fence differs from the rejected stage")
		}
	} else if err := c.checkExecutedVerifier(ctx, cfg, service, call, *admission.Delivery.Receipt); err != nil {
		return empty, err
	}
	current, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	return current, current.CheckVerificationRejection(evidence)
}

func (c *Controller) checkExecutedVerifier(ctx context.Context, cfg ClampDeliveryConfig, service worker.Service, call contracts.DeliveryCall, stage contracts.DeliveryStageResult) error {
	delivery := ClampDelivery{Enrollment: c.enrollment, CandidateRoot: cfg.CandidateRoot, Task: cfg.Task, VerificationTarget: cfg.VerifierTarget}
	proposal, err := candidate.ReadRetainedProposal(ctx, cfg.CandidateRoot, c.enrollment, deliveryLaunch(call, "builder"))
	if err != nil {
		return err
	}
	request, err := delivery.verificationRequest(call, proposal)
	if err != nil {
		return err
	}
	record, err := service.StoredVerificationReceipt(ctx, request)
	if err != nil {
		return err
	}
	actual, err := contracts.Digest(record)
	if err != nil || actual != stage.EvidenceSHA256 {
		return contracts.Reject(contracts.CodeConflict, "worker receipt differs from the rejected stage")
	}
	if record.Authorization == nil {
		return contracts.Reject(contracts.CodeConflict, "rejected verifier receipt has no retained authorization")
	}
	if stage.Outcome == contracts.DeliveryStopped {
		observation := record.Observation
		if record.State != contracts.LaunchStopped || record.LeaseOccupied || observation == nil ||
			observation.InvocationID == "" || !observation.StopProof.Complete() {
			return contracts.Reject(contracts.CodeConflict, "stop evidence does not prove the verifier launched and stopped")
		}
		return nil
	}
	check, err := verifiedCheckForPolicy(record, *request.Verification, record.Authorization.PolicySHA256)
	if err != nil || check.Verdict != "failed" {
		return contracts.Reject(contracts.CodeConflict, "worker receipt does not prove a failed check")
	}
	return nil
}
