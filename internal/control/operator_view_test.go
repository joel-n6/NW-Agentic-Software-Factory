package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestOperatorWorkProjectsReviewAndQuarantine(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	m := contracts.Manifest{TaskID: "task", SubmissionID: "submission", IssuedAt: now, Message: "private task instructions"}
	digest := contracts.SHA256([]byte("evidence"))
	admission := contracts.Admission{State: "RUNNING", RequestDigest: digest, Delivery: &contracts.DeliveryProgress{
		State: "RUNNING", Call: contracts.DeliveryCall{Stage: contracts.DeliveryVerify, Candidate: "candidate", Deadline: now.Add(time.Minute)},
	}}
	view := operatorWork(m, admission, now)
	if view.State != "waiting-for-checks" || view.CandidateRevision != "candidate" || view.Deadline == nil ||
		!slices.Equal(view.PermittedNextActions, []string{"cancel"}) {
		t.Fatalf("incorrect active verification summary: %+v", view)
	}
	admission.State, admission.Delivery.State = "WAITING_DECISION", "WAITING_DECISION"
	admission.Delivery.Call.Attempt = 1
	admission.Delivery.Receipt = &contracts.DeliveryStageResult{Outcome: contracts.DeliveryRejected, EvidenceSHA256: digest}
	view = operatorWork(m, admission, now)
	if view.State != "waiting-for-review" || view.EvidenceSHA256 != digest ||
		!slices.Equal(view.PermittedNextActions, []string{"request-changes", "cancel"}) {
		t.Fatalf("rejected verifier offered the wrong decision: %+v", view)
	}
	admission.Delivery.Call.Attempt = 2
	admission.Delivery.Receipt.Outcome = contracts.DeliveryAccepted
	admission.Delivery.Receipt.Review = &contracts.DeliveryReviewInput{Bundle: contracts.Artifact{RelativePath: "private/bundle"}}
	view = operatorWork(m, admission, now)
	if !slices.Equal(view.PermittedNextActions, []string{"approve", "cancel"}) {
		t.Fatalf("final repair offered the wrong decision: %+v", view)
	}
	encoded, err := json.Marshal(view)
	if err != nil || strings.Contains(string(encoded), "private") {
		t.Fatalf("view exposed private material: %s, %v", encoded, err)
	}
	admission.State, admission.Delivery = "UNKNOWN", nil
	view = operatorWork(m, admission, now)
	if view.State != "quarantined" || view.EvidenceSHA256 != "" || len(view.PermittedNextActions) != 0 {
		t.Fatalf("unconfirmed lineage offered a control: %+v", view)
	}
}

func TestOperatorWorkProjectsClarificationWithoutApproval(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	hash := contracts.SHA256([]byte("question"))
	m := contracts.Manifest{}
	d := &contracts.DeliveryProgress{State: "WAITING_CLARIFICATION", QuestionSHA256: hash,
		Call:     contracts.DeliveryCall{Candidate: "candidate"},
		Question: &contracts.ClarificationQuestion{ExpiresAt: now.Add(time.Minute)}}
	view := operatorWork(m, contracts.Admission{State: d.State, Delivery: d}, now)
	if view.State != "waiting-for-input" || view.QuestionSHA256 != hash || view.CandidateRevision != "candidate" ||
		view.Deadline == nil || !view.Deadline.Equal(d.Question.ExpiresAt) ||
		!slices.Equal(view.PermittedNextActions, []string{"clarify", "cancel"}) {
		t.Fatalf("the exact open question offered the wrong action: %+v", view)
	}
	view = operatorWork(m, contracts.Admission{State: d.State, Delivery: d}, d.Question.ExpiresAt)
	if len(view.PermittedNextActions) != 0 {
		t.Fatalf("an expired clarification offered an action: %+v", view)
	}
}
