package contracts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFundedPublicTaskBindsExplicitLunaWithoutChangingSyntheticInput(t *testing.T) {
	const initial = "print(0)\n"
	task := PublicFileTask{SchemaVersion: Version, File: "sample.py", Instructions: "Correct the output.",
		PreimageSHA256: SHA256([]byte(initial)), CheckSHA256: SHA256([]byte("verification"))}
	input := PublicTaskInput{Task: task, Preimage: initial, Model: PublicTaskLunaModel}
	synthetic, err := input.Binding()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(synthetic)
	if err != nil || strings.Contains(string(encoded), "funded_public_task") {
		t.Fatalf("synthetic binding changed wire shape: %s, %v", encoded, err)
	}
	input.FundedPublicTask = true
	funded, err := input.Binding()
	if err != nil || !funded.FundedPublicTask || funded.TaskSHA256 != synthetic.TaskSHA256 || funded.PromptSHA256 != synthetic.PromptSHA256 {
		t.Fatalf("funded mode did not preserve the task and prompt while binding its grant: %+v, %v", funded, err)
	}
	for _, model := range []string{"", CodexSmokeModel} {
		wrong := input
		wrong.Model = model
		if _, err := wrong.Binding(); err == nil {
			t.Fatalf("funded mode accepted the Sol selection %q", model)
		}
	}
	input.Repair = &PublicTaskRepair{
		Reason: RepairOwnerRevision, CandidateRevision: "candidate", EvidenceSHA256: SHA256([]byte("owner review")),
		Prior: "print(1)\n", PriorSHA256: SHA256([]byte("print(1)\n")),
	}
	if _, err := input.Binding(); err == nil {
		t.Fatal("funded mode accepted a synthetic repair input")
	}
	input.FundedPublicTask = false
	if _, err := input.Binding(); err != nil {
		t.Fatalf("synthetic public task lost its repair path: %v", err)
	}
}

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
