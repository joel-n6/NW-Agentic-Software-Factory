package control

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Test only the binding after restore. WithReviewedHandoff verifies actual
// history and signatures, which these synthetic decisions cannot establish.
func TestRestoredAdvance(t *testing.T) {
	_, _, p, plan, _ := advanceFixture(t)
	for _, name := range []string{"exact", "owner", "unsigned", "other original", "different bundle", "different publication", "other pull", "other run", "failed", "first attempt", "denied", "wrong parent", "changed file", "stale receipt", "changed call"} {
		t.Run(name, func(t *testing.T) {
			a := restoredChildFixture(p, plan)
			d, progress := a.DraftRepair, a.Delivery
			view, callRepair := progress.Receipt.Review, progress.Call.DraftRepair
			switch name {
			case "owner":
				d.OwnerUID = 50
			case "unsigned":
				d.Service.Signature = ""
			case "other original":
				d.OriginalRun.RunID = "other"
			case "different bundle":
				d.HandoffEvidenceSHA256 = plan.Handoff
			case "different publication":
				d.Feedback.PublicationSHA256 = plan.Handoff
			case "other pull":
				d.Feedback.PullRequestNumber = "17"
			case "other run":
				a.Run.RunID = "other"
			case "failed":
				a.State = "FAILED"
			case "first attempt":
				progress.Call.Attempt = 1
			case "denied":
				progress.Call.Decision = nil
			case "wrong parent":
				view.ParentRevision = p.Pull.Base
			case "changed file":
				view.File = "other.py"
			case "stale receipt":
				progress.Receipt.Candidate = p.Pull.Head
			case "changed call":
				callRepair.Service.Signature = "different"
			}
			if name != "changed call" {
				*callRepair = *d
			}
			got, err := p.restoredAdvance(a)
			if name == "exact" {
				plan.Decision, _ = contracts.Digest(*d)
				if err != nil || got != plan {
					t.Fatalf("advance %v %v", got, err)
				}
			} else if err == nil || got != (repairAdvancePlan{}) {
				t.Fatal("accepted mismatched handoff")
			}
		})
	}
}

func restoredChildFixture(p repairPublication, plan repairAdvancePlan) contracts.Admission {
	d := contracts.DraftRepair{OriginalRun: p.Draft.Run, HandoffEvidenceSHA256: p.Draft.Handoff,
		OriginalRequestSHA256: contracts.SHA256([]byte("request")), Service: contracts.DraftRepairServiceDecision{Signature: "fixture"},
		OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: p.Pull.Head, File: "docs/trials/percent.py"},
		Feedback:       contracts.DraftRepairFeedback{Kind: contracts.DraftRepairCheckFailure, PublicationSHA256: plan.Publication, RepositoryID: "23", PullRequestID: "54", PullRequestNumber: "16", BaseRevision: p.Pull.Base, HeadRevision: p.Pull.Head}}
	view := contracts.DeliveryReviewInput{ParentRevision: p.Pull.Head, BaseRevision: p.Pull.Base, File: d.OriginalReview.File, CandidateRevision: plan.Successor}
	callRepair := d
	progress := contracts.DeliveryProgress{State: "SUCCEEDED", Call: contracts.DeliveryCall{Stage: contracts.DeliveryHandoff, Attempt: 2, Run: plan.Run, DraftRepair: &callRepair, Candidate: plan.Successor, Decision: &contracts.DeliveryDecision{Action: contracts.DeliveryApprove}},
		Receipt: &contracts.DeliveryStageResult{Candidate: plan.Successor, Review: &view, Outcome: contracts.DeliveryAccepted}}
	return contracts.Admission{Scope: p.Pull.Scope, State: "SUCCEEDED", Run: plan.Run, Artifact: &contracts.Artifact{SHA256: plan.Handoff}, DraftRepair: &d, RequestDigest: d.OriginalRequestSHA256, Delivery: &progress}
}
