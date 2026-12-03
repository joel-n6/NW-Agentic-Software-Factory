package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// OperatorFailedVerification confirms that a current rejection records an actual
// failed check. A pre-dispatch fence can produce the same durable stage outcome.
func (c *Controller) OperatorFailedVerification(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidence string, cfg ClampDeliveryConfig) (contracts.Admission, error) {
	var empty contracts.Admission
	digest, err := contracts.Digest(cfg)
	if err != nil || !m.DeliverCandidate || c.enrollment.Delivery == nil || digest != c.enrollment.Delivery.ConfigSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "verifier lookup requires the enrolled delivery configuration")
	}
	admission, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	if err := admission.CheckFailedVerification(evidence); err != nil {
		return empty, err
	}
	delivery := ClampDelivery{Enrollment: c.enrollment, CandidateRoot: cfg.CandidateRoot, Task: cfg.Task, VerificationTarget: cfg.VerifierTarget}
	request, err := delivery.verificationRequest(ctx, admission.Delivery.Call)
	if err != nil {
		return empty, err
	}
	record, err := (worker.Service{Root: cfg.Verifier.StateRoot}).StoredReceipt(ctx, request)
	if err != nil {
		return empty, err
	}
	actual, err := contracts.Digest(record)
	if err != nil || actual != evidence {
		return empty, contracts.Reject(contracts.CodeConflict, "worker receipt differs from the rejected stage")
	}
	check, err := verifiedCheck(record, *request.Verification)
	if err != nil || check.Verdict != "failed" {
		return empty, contracts.Reject(contracts.CodeConflict, "worker receipt does not prove a failed check")
	}
	current, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	return current, current.CheckFailedVerification(evidence)
}
