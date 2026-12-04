package contracts

import (
	"encoding/json"
	"errors"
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

func TestDraftRepairPromptPinsOwnerCorrectionAndPreviousFile(t *testing.T) {
	const base, prior, correction = "print(0)\n", "print(1)\n", "Use the approved rounding rule for negative minutes."
	digest := SHA256([]byte("verification"))
	task := PublicFileTask{SchemaVersion: Version, File: "minutes.py", Instructions: "Round to hours.",
		PreimageSHA256: SHA256([]byte(base)), CheckSHA256: digest}
	input := PublicTaskInput{Task: task, Preimage: base, Repair: &PublicTaskRepair{
		Reason: RepairDraftFeedback, CandidateRevision: "exact-draft-revision", EvidenceSHA256: digest,
		Prior: prior, PriorSHA256: SHA256([]byte(prior)), Correction: correction,
	}}
	first, err := input.Binding()
	prompt := input.Prompt()
	if err != nil || !strings.Contains(prompt, correction) || !strings.Contains(prompt, prior) ||
		strings.Contains(prompt, base) || strings.Contains(prompt, digest) || strings.Contains(prompt, input.Repair.CandidateRevision) {
		t.Fatalf("repair prompt differs from the approved correction and prior file: %v", err)
	}
	input.Repair.Correction = "The new owner correction."
	second, err := input.Binding()
	if err != nil || second.TaskSHA256 != first.TaskSHA256 || second.PromptSHA256 == first.PromptSHA256 {
		t.Fatalf("changing the correction did not preserve the task and change the prompt digest: %v", err)
	}
	input.Repair.Reason = RepairOwnerRevision
	if err := input.Validate(); err == nil {
		t.Fatal("a different repair mode accepted the draft correction")
	}
	input.Repair.Reason = RepairDraftFeedback
	input.Repair.Correction = ""
	if err := input.Validate(); err == nil {
		t.Fatal("draft repair accepted an empty correction")
	}
}

func TestDraftRepairPromptTransportBoundary(t *testing.T) {
	const base = "print(0)\n"
	prior := strings.Repeat("x", maxPublicTaskPreimage-1) + "\n"
	check := SHA256([]byte("check"))
	input := PublicTaskInput{Task: PublicFileTask{
		SchemaVersion: Version, File: "minutes.py", Instructions: strings.Repeat("x", MaxPublicTaskInstructions),
		PreimageSHA256: SHA256([]byte(base)), CheckSHA256: check,
	}, Preimage: base, Repair: &PublicTaskRepair{
		Reason: RepairDraftFeedback, CandidateRevision: "draft", EvidenceSHA256: check,
		Prior: prior, PriorSHA256: SHA256([]byte(prior)),
	}}
	allowed := 15000 - len(input.Prompt())
	input.Repair.Correction = strings.Repeat("x", allowed-2) + "é"
	if got := len(input.Prompt()); got != 15000 {
		t.Fatalf("rendered %d bytes instead of an exact-limit prompt", got)
	}
	if _, err := input.Binding(); err != nil {
		t.Fatalf("the guest accepts exactly 15,000 bytes: %v", err)
	}
	input.Repair.Correction += "x"
	if got := len(input.Prompt()); got != 15001 {
		t.Fatalf("rendered %d bytes instead of one byte over the limit", got)
	}
	var bound *DraftRepairPromptLimitError
	if _, err := input.Binding(); !errors.As(err, &bound) || bound.CorrectionBytesAllowed != allowed {
		t.Fatalf("expected a correction budget of %d UTF-8 bytes, got %v", allowed, err)
	}
}
