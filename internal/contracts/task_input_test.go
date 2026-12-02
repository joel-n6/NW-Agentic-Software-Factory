package contracts

import (
	"strings"
	"testing"
)

func TestPublicTaskRepairPromptsUsePriorFileAndClosedReason(t *testing.T) {
	const base = "print('initial')\n"
	const previous = "print('previous candidate')\n"
	input := PublicTaskInput{Task: PublicFileTask{
		SchemaVersion: Version, File: "sample.py", Instructions: "Print a sample value.",
		PreimageSHA256: SHA256([]byte(base)), CheckSHA256: SHA256([]byte("check")),
	}, Preimage: base}
	initial, err := input.Binding()
	if err != nil || !strings.Contains(input.Prompt(), base) {
		t.Fatal("initial input should carry the reviewed base file")
	}
	const candidate = "candidate-identifier"
	evidence := SHA256([]byte("retained evidence"))
	repair := PublicTaskRepair{CandidateRevision: candidate, EvidenceSHA256: evidence, PriorSHA256: SHA256([]byte(previous)), Prior: previous}
	input.Repair = &repair
	seen := map[string]bool{initial.PromptSHA256: true}
	for reason, text := range map[string]string{
		RepairVerificationRejected: "Verification rejected the previous candidate.",
		RepairOwnerRevision:        "The owner requested a revision of the previous candidate.",
	} {
		repair.Reason = reason
		binding, err := input.Binding()
		prompt := input.Prompt()
		if err != nil || binding.TaskSHA256 != initial.TaskSHA256 || seen[binding.PromptSHA256] ||
			!strings.Contains(prompt, previous) || !strings.Contains(prompt, text) ||
			strings.Contains(prompt, base) || strings.Contains(prompt, candidate) || strings.Contains(prompt, evidence) {
			t.Fatalf("repair prompt %s must carry only the approved task, prior file and closed reason: %v", reason, err)
		}
		seen[binding.PromptSHA256] = true
	}
	repair.Reason = "arbitrary diagnostic text"
	if _, err := input.Binding(); err == nil {
		t.Fatal("unknown repair reason was accepted")
	}
}
