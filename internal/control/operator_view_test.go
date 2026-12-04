package control

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	view := operatorWork(m, admission, now, false)
	if view.State != "waiting-for-checks" || view.CandidateRevision != "candidate" || view.Deadline == nil ||
		!slices.Equal(view.PermittedNextActions, []string{"cancel"}) {
		t.Fatalf("incorrect active verification summary: %+v", view)
	}
	admission.State, admission.Delivery.State = "WAITING_DECISION", "WAITING_DECISION"
	admission.Delivery.Call.Attempt = 1
	admission.Delivery.Receipt = &contracts.DeliveryStageResult{Outcome: contracts.DeliveryRejected, EvidenceSHA256: digest}
	view = operatorWork(m, admission, now, false)
	if view.State != "waiting-for-review" || view.EvidenceSHA256 != digest ||
		!slices.Equal(view.PermittedNextActions, []string{"request-changes", "cancel"}) {
		t.Fatalf("rejected verifier offered the wrong decision: %+v", view)
	}
	if funded := operatorWork(m, admission, now, true); !slices.Equal(funded.PermittedNextActions, []string{"cancel"}) {
		t.Fatalf("funded run offered a repair following failed verification: %+v", funded)
	}
	admission.Delivery.Receipt.FailureReason = contracts.PythonStdoutLimit
	view = operatorWork(m, admission, now, false)
	if view.Reason != "candidate stdout exceeded the 256-byte limit" ||
		!slices.Equal(view.PermittedNextActions, []string{"request-changes", "cancel"}) {
		t.Fatalf("overflow on the first attempt offered the wrong next action: %+v", view)
	}
	admission.State, admission.Delivery.State = "FAILED", "FAILED"
	view = operatorWork(m, admission, now, false)
	if strings.Contains(view.Reason, "stdout") || len(view.PermittedNextActions) != 0 {
		t.Fatalf("expired review was reported as a failed repair: %+v", view)
	}
	admission.Delivery.Call.Attempt = 2
	view = operatorWork(m, admission, now, false)
	if view.State != "failed" || view.Reason != "candidate stdout exceeded the 256-byte limit" || len(view.PermittedNextActions) != 0 {
		t.Fatalf("second rejected attempt lost its reason or allowed further work: %+v", view)
	}
	admission.State, admission.Delivery.State = "WAITING_DECISION", "WAITING_DECISION"
	admission.Delivery.Receipt.FailureReason = ""
	admission.Delivery.Receipt.Outcome = contracts.DeliveryAccepted
	admission.Delivery.Receipt.Review = &contracts.DeliveryReviewInput{Bundle: contracts.Artifact{RelativePath: "private/bundle"}}
	admission.Delivery.Call.Attempt = 1
	if funded := operatorWork(m, admission, now, true); !slices.Equal(funded.PermittedNextActions, []string{"approve", "cancel"}) {
		t.Fatalf("funded run did not retain the initial exact approval: %+v", funded)
	}
	admission.Delivery.Call.Attempt = 2
	view = operatorWork(m, admission, now, false)
	if !slices.Equal(view.PermittedNextActions, []string{"approve", "cancel"}) {
		t.Fatalf("final repair offered the wrong decision: %+v", view)
	}
	encoded, err := json.Marshal(view)
	if err != nil || strings.Contains(string(encoded), "private") {
		t.Fatalf("view exposed private material: %s, %v", encoded, err)
	}
	admission.State, admission.Delivery = "UNKNOWN", nil
	view = operatorWork(m, admission, now, false)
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
	view := operatorWork(m, contracts.Admission{State: d.State, Delivery: d}, now, false)
	if view.State != "waiting-for-input" || view.QuestionSHA256 != hash || view.CandidateRevision != "candidate" ||
		view.Deadline == nil || !view.Deadline.Equal(d.Question.ExpiresAt) ||
		!slices.Equal(view.PermittedNextActions, []string{"clarify", "cancel"}) {
		t.Fatalf("the exact open question offered the wrong action: %+v", view)
	}
	view = operatorWork(m, contracts.Admission{State: d.State, Delivery: d}, d.Question.ExpiresAt, false)
	if len(view.PermittedNextActions) != 0 {
		t.Fatalf("an expired clarification offered an action: %+v", view)
	}
}

func TestOperatorWorkLabelsHandoffAsRecordedAfterArtifactLoss(t *testing.T) {
	body := []byte("retained evidence")
	path := filepath.Join(t.TempDir(), "evidence.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := contracts.SHA256(body)
	a := contracts.Admission{State: "SUCCEEDED", Artifact: &contracts.Artifact{RelativePath: "evidence.json", SHA256: digest, Size: int64(len(body))},
		Delivery: &contracts.DeliveryProgress{State: "SUCCEEDED", Call: contracts.DeliveryCall{Stage: contracts.DeliveryHandoff, Candidate: "exact-candidate"}}}
	before := operatorWork(contracts.Manifest{}, a, time.Now(), false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	view := operatorWork(contracts.Manifest{}, a, time.Now(), false)
	if view.State != "handed-off" || view.ArtifactSHA256 != digest || view.Reason != before.Reason ||
		!strings.Contains(view.Reason, "Temporal recorded") || !strings.Contains(view.Reason, "evidence or restore-check") ||
		len(view.PermittedNextActions) != 0 {
		t.Fatalf("summary misstated the recorded handoff as current artifact availability: %+v", view)
	}
}

func TestOperatorWorkShowsPlanWaitBeforeDispatch(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	wait := &contracts.DeliveryProgress{State: contracts.DeliveryWaitingPlan,
		Call: contracts.DeliveryCall{Stage: contracts.DeliveryBuild, Candidate: "previous-draft", Deadline: now.Add(time.Minute)}}
	a := contracts.Admission{State: wait.State, Delivery: wait}
	view := operatorWork(contracts.Manifest{}, a, now, false)
	if view.State != "waiting-for-input" || view.CandidateRevision != "" || view.Deadline == nil || !view.Deadline.Equal(wait.Call.Deadline) ||
		!slices.Equal(view.PermittedNextActions, []string{"prepare-attempt", "cancel"}) {
		t.Fatalf("plan wait did not expose correct authority: %+v", view)
	}
	expired := operatorWork(contracts.Manifest{}, a, wait.Call.Deadline, false)
	if len(expired.PermittedNextActions) != 0 {
		t.Fatalf("expired plan wait offered an effect: %+v", expired)
	}
}
