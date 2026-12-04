package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/client"
)

// SubmitClarification receives the UID authenticated by the local owner socket.
// Only the typed receipt, with the hashes and no private notes, reaches Temporal.
func (c *Controller) SubmitClarification(ctx context.Context, enrollment contracts.EnrollmentReceipt,
	m contracts.Manifest, runID string, uid uint32, reply contracts.OperatorClarification) (contracts.Admission, error) {
	if !m.RequireClarification || reply.Validate() != nil {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "invalid delivery clarification")
	}
	a, err := c.OperatorStatus(ctx, enrollment, m, runID)
	if err != nil {
		return a, err
	}
	if a.Delivery == nil {
		return a, contracts.Reject(contracts.CodeConflict, "delivery clarification is unavailable")
	}
	store := evidence.Store{Root: c.enrollment.EvidenceRoot}
	for _, accepted := range a.Delivery.Clarifications {
		if accepted.Reply.ID != reply.Reply.ID {
			continue
		}
		if accepted.Reply != reply.Reply || accepted.OwnerUID != uid {
			return a, contracts.Reject(contracts.CodeConflict, "clarification reply ID was already used")
		}
		return a, store.VerifyClarification(ctx, a, accepted)
	}
	q := a.Delivery.Question
	if a.State != "WAITING_CLARIFICATION" || q == nil {
		return a, contracts.Reject(contracts.CodeConflict, "delivery has no matching pending clarification")
	}
	if reply.Reply.QuestionSHA256 != a.Delivery.QuestionSHA256 {
		return a, contracts.Reject(contracts.CodeConflict, "reply does not match the pending clarification")
	}
	if !c.now().Before(q.ExpiresAt) {
		return a, contracts.Reject(contracts.CodeExpired, "clarification deadline has passed")
	}
	sealed, err := store.RecordClarification(ctx, a, *q, uid, reply)
	if err != nil {
		return a, err
	}
	update, _ := contracts.Digest(sealed)
	handle, err := c.client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
		UpdateID: update, WorkflowID: a.Run.WorkflowID, RunID: a.Run.RunID, UpdateName: workflows.DeliveryClarificationUpdate,
		WaitForStage: client.WorkflowUpdateStageCompleted, Args: []any{sealed},
	})
	if err != nil {
		return a, deliveryDecisionError(err)
	}
	var accepted contracts.ClarificationReceipt
	if err := handle.Get(ctx, &accepted); err != nil {
		return a, deliveryDecisionError(err)
	}
	if accepted != sealed {
		return a, contracts.Reject(contracts.CodeConflict, "clarification readback differs from the owner submission")
	}
	return c.OperatorStatus(ctx, enrollment, m, runID)
}

func verifyRetainedClarifications(ctx context.Context, store evidence.Store, a contracts.Admission, receipts []contracts.ClarificationReceipt) error {
	for _, receipt := range receipts {
		if err := store.VerifyClarification(ctx, a, receipt); err != nil {
			return err
		}
	}
	return nil
}
