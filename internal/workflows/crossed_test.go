package workflows_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// Both repair routes may refer to exactly the same candidate. Only the
// evidence for the pending stage can authorize the remaining build.
func TestRepairProofCannotCrossStages(t *testing.T) {
	for _, stage := range []string{contracts.DeliveryVerify, contracts.DeliveryReview} {
		t.Run(stage, func(t *testing.T) {
			env, in, store := deliveryTest(t)
			registerActivity(env, in.Enrollment.EvidenceRoot, store)
			var proof string
			var review *contracts.DeliveryReviewInput
			var builds []contracts.DeliveryCall
			env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
				c := step.Call
				if c.Stage == contracts.DeliveryBuild {
					builds = append(builds, c)
				}
				if c.Stage == contracts.DeliveryVerify && c.Attempt == 1 {
					failed := deliveryResult(c, contracts.DeliveryRejected)
					proof = failed.EvidenceSHA256
					if stage == contracts.DeliveryVerify {
						alt := c
						alt.Stage = contracts.DeliveryReview
						alt.Predecessor = deliveryResult(c, contracts.DeliveryAccepted).EvidenceSHA256
						receipt := deliveryResult(alt, contracts.DeliveryAccepted)
						if alt.Validate() != nil || alt.CheckResult(receipt) != nil {
							return contracts.DeliveryStageResult{}, errors.New("invalid alternate review fixture")
						}
						proof = receipt.EvidenceSHA256
						return failed, nil
					}
				}
				r := deliveryResult(c, contracts.DeliveryAccepted)
				if c.Stage == contracts.DeliveryReview {
					review = r.Review
				}
				if c.Stage == contracts.DeliveryHandoff {
					r.Review, r.Artifact, r.EvidenceSHA256 = review, &review.Bundle, c.Predecessor
				}
				return r, nil
			}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
			var wrong, valid, excess, approval decisionResult
			var original contracts.DeliveryProgress
			env.RegisterDelayedCallback(func() {
				original = readDeliveryProgress(t, env, in)
				if original.State != "WAITING_DECISION" || original.Call.Stage != stage || original.Receipt == nil {
					t.Error("missing original decision")
					return
				}
				crossed := deliveryDecision("repair", contracts.DeliveryRepair, original)
				crossed.EvidenceSHA256 = proof
				if crossed.Validate() != nil || proof == original.Receipt.EvidenceSHA256 {
					t.Error("need a different well-formed proof")
					return
				}
				submitDeliveryDecision(t, env, in, "wrong", crossed, &wrong)
			}, 15*time.Second)
			env.RegisterDelayedCallback(func() {
				var conflict *temporal.ApplicationError
				if !wrong.called || !errors.As(wrong.err, &conflict) || conflict.Type() != contracts.CodeConflict ||
					len(builds) != 1 || !reflect.DeepEqual(original, readDeliveryProgress(t, env, in)) {
					t.Error("crossed proof did not leave the original decision intact")
					return
				}
				submitDeliveryDecision(t, env, in, "correct", deliveryDecision("repair", contracts.DeliveryRepair, original), &valid)
			}, 25*time.Second)
			env.RegisterDelayedCallback(func() {
				p := readDeliveryProgress(t, env, in)
				if p.Call.Attempt != 2 || p.Call.Stage != contracts.DeliveryReview || p.Receipt == nil || p.Call.Candidate == original.Call.Candidate {
					t.Error("missing independent second review")
					return
				}
				submitDeliveryDecision(t, env, in, "extra", deliveryDecision("extra", contracts.DeliveryRepair, p), &excess)
				submitDeliveryDecision(t, env, in, "approve", deliveryDecision("approve", contracts.DeliveryApprove, p), &approval)
			}, 40*time.Second)
			env.ExecuteWorkflow(deliveryParent, in)
			out := deliveryOutcome(t, env)
			if !valid.called || valid.err != nil || !excess.called || excess.err == nil || !approval.called || approval.err != nil ||
				len(builds) != 2 || builds[1].Decision == nil || *builds[1].Decision != valid.decision || builds[1].Predecessor != original.Receipt.EvidenceSHA256 ||
				out.Progress.State != "SUCCEEDED" || out.Evidence == nil {
				t.Fatal("expected exactly one repair and approved handoff")
			}
		})
	}
}
