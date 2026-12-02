package contracts

import "testing"

func TestOperatorReviewNotes(t *testing.T) {
	digest := SHA256([]byte("bounded input"))
	r := OperatorReview{Decision: DeliveryDecision{ID: "review-one", Action: DeliveryApprove, Run: RunRef{"workflow", "run"},
		RequestSHA256: digest, Candidate: "commit", EvidenceSHA256: digest}, Findings: "Checked both limits against the recorded diff."}
	r.Decision.FindingsSHA256 = SHA256([]byte(r.Findings))
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.Findings = "different"
	if r.Validate() == nil {
		t.Fatal("different findings accepted under old digest")
	}
	r.Findings = ""
	r.Decision.FindingsSHA256 = ""
	if r.Validate() == nil {
		t.Fatal("approval without review notes")
	}
	r.Decision.Action = DeliveryRepair
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}
