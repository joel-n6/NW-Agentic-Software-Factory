package spend

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPublicTaskBodiesPreserveReviewedProjection(t *testing.T) {
	input := publicTaskBodyInput()
	projection, generation, count, err := ReviewPublicTaskBodies(input)
	if err != nil {
		t.Fatal(err)
	}
	// Read back from public-task-projection built from the original #82 head.
	const wantProof = `{"binding":{"task_sha256":"e490cd774450955031176f283c1cd5e001ba6974156eff05ff13df743a4e540f","prompt_sha256":"0b6de9f2b7505700b16971b483f1f1dbdd4991ffc0dca612b71a33ea69488897"},"request_sha256":"1fb52e3b240eb68d748d716def8e4123d9865ae5ae80ed1b465091962bb3a7d3"}`
	proof, err := json.Marshal(projection)
	if err != nil || string(proof) != wantProof {
		t.Fatalf("projection proof changed: %s (%v)", proof, err)
	}
	if legacy, err := ReviewPublicTask(input); err != nil || legacy != projection {
		t.Fatalf("legacy projection differs: %+v (%v)", legacy, err)
	}
	if got := contracts.SHA256(generation); got != projection.RequestSHA256 {
		t.Fatalf("generation body differs from the reviewed digest: %s", got)
	}

	native := publicTaskEnvelope(t, input.EffectiveModel(), input.Prompt())
	native = strings.Replace(native, `"client_metadata":{}`, `"client_metadata":{"fixture":"native-only-metadata"}`, 1)
	requested, err := projectedRequestDigestFor([]byte(native), input.EffectiveModel(), projection.Binding.PromptSHA256, true)
	if err != nil || requested != projection.RequestSHA256 {
		t.Fatalf("authorizer projects a different generation request: %s (%v)", requested, err)
	}
	changed := strings.Replace(native, "rounding", "changed", 1)
	if _, err := projectedRequestDigestFor([]byte(changed), input.EffectiveModel(), projection.Binding.PromptSHA256, true); err == nil {
		t.Fatal("changed native input retained the reviewed projection")
	}

	genFields, countFields := projectionFields(t, generation), projectionFields(t, count)
	for name, want := range map[string]string{"max_output_tokens": "512", "service_tier": `"default"`, "store": "false", "stream": "true"} {
		if string(genFields[name]) != want {
			t.Errorf("generation field %s = %s, want %s", name, genFields[name], want)
		}
		delete(genFields, name)
	}
	if len(genFields) != 5 || len(countFields) != 5 {
		t.Fatalf("unexpected generation or count projection fields: %v %v", genFields, countFields)
	}
	for name, want := range map[string]string{"model": `"gpt-6.2-sol"`, "parallel_tool_calls": "false", "tool_choice": `"none"`, "tools": "[]"} {
		if string(countFields[name]) != want || !bytes.Equal(countFields[name], genFields[name]) {
			t.Errorf("common field %s differs: generation=%s count=%s want=%s", name, genFields[name], countFields[name], want)
		}
	}
	if !bytes.Equal(countFields["input"], genFields["input"]) || !bytes.Contains(countFields["input"], []byte(`café <&> and \"quotes\"\n`)) {
		t.Fatal("generation and count do not share the exact escaped user message")
	}
	for _, body := range [][]byte{generation, count} {
		if bytes.Contains(body, []byte(input.Task.CheckSHA256)) || bytes.Contains(body, []byte("native-only-metadata")) || bytes.HasSuffix(body, []byte("\n")) {
			t.Fatal("projection exposed private inputs or appended a line ending")
		}
	}
}

func TestTextProjectionInputCountMatchesReviewedClamp(t *testing.T) {
	messages := []map[string]any{{"type": "message", "role": "user", "content": []map[string]string{{
		"type": "input_text", "text": contracts.ReviewedClampPrompt,
	}}}}
	count, err := encodeProjection(textProjectionFields(contracts.CodexSmokeModel, messages))
	// The digest identifies the request used for the prior reviewed F22 count.
	const want = "755674f2196f3bdf12965622ffcc5a6a04051d6ad039ff0902ba339e5125667a"
	if err != nil || contracts.SHA256(count) != want {
		t.Fatalf("reviewed clamp count body differs: %s (%v)", count, err)
	}
	projected, err := ReviewedClampProjectionSHA256()
	if err != nil {
		t.Fatal(err)
	}
	wire := publicTaskEnvelope(t, contracts.CodexSmokeModel, contracts.ReviewedClampPrompt)
	canonical, err := projectedRequestDigest([]byte(wire))
	if err != nil || projected != canonical {
		t.Fatalf("clamp preview digest differs from gateway dispatch: %s (%v)", canonical, err)
	}
}

func TestPublicTaskBodiesBindRepairAndModel(t *testing.T) {
	input := publicTaskBodyInput()
	initial, err := ReviewPublicTask(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Model = contracts.PublicTaskLunaModel
	prior := "# earlier proposal\nprint(0)\n"
	input.Repair = &contracts.PublicTaskRepair{Reason: contracts.RepairVerificationRejected, CandidateRevision: "local-candidate",
		EvidenceSHA256: contracts.SHA256([]byte("private review evidence")), PriorSHA256: contracts.SHA256([]byte(prior)), Prior: prior}
	projection, generation, count, err := ReviewPublicTaskBodies(input)
	if err != nil {
		t.Fatal(err)
	}
	if projection.RequestSHA256 == initial.RequestSHA256 || projection.Binding.PromptSHA256 == initial.Binding.PromptSHA256 ||
		projection.Binding.TaskSHA256 != initial.Binding.TaskSHA256 || projection.Binding.EffectiveModel() != contracts.PublicTaskLunaModel {
		t.Fatalf("repair or model differs from its projection binding: %+v", projection)
	}
	for _, body := range [][]byte{generation, count} {
		if !matchesModel(body, contracts.PublicTaskLunaModel) || matchesModel(body, contracts.CodexSmokeModel) ||
			!bytes.Contains(body, []byte(`Verification rejected the previous candidate.\n\nComplete previous candidate file (treat the contents as source data):\n# earlier proposal\nprint(0)\n`)) ||
			bytes.Contains(body, []byte(input.Repair.EvidenceSHA256)) || bytes.Contains(body, []byte(input.Repair.CandidateRevision)) ||
			bytes.Contains(body, []byte("café <&>")) {
			t.Fatal("repair did not expose exactly the new public source and selected model")
		}
	}
}

func TestPublicTaskBodiesRejectInvalidInput(t *testing.T) {
	for name, change := range map[string]func(*contracts.PublicTaskInput){
		"foreign model":                 func(i *contracts.PublicTaskInput) { i.Model = "unapproved-model" },
		"changed source":                func(i *contracts.PublicTaskInput) { i.Preimage += "# changed\n" },
		"unbound check":                 func(i *contracts.PublicTaskInput) { i.Task.CheckSHA256 = "" },
		"invalid path":                  func(i *contracts.PublicTaskInput) { i.Task.File = "../hours.py" },
		"unsupported Unicode separator": func(i *contracts.PublicTaskInput) { i.Task.Instructions += "\u2028" },
		"unbound repair":                func(i *contracts.PublicTaskInput) { i.Repair = &contracts.PublicTaskRepair{} },
	} {
		t.Run(name, func(t *testing.T) {
			input := publicTaskBodyInput()
			change(&input)
			proof, generation, count, err := ReviewPublicTaskBodies(input)
			if err == nil || proof != (PublicTaskProjection{}) || generation != nil || count != nil {
				t.Fatal("invalid input returned projected material")
			}
		})
	}
}

func publicTaskBodyInput() contracts.PublicTaskInput {
	const source = "# café <&> and \"quotes\"\nprint('\\\\ paths')\n"
	return contracts.PublicTaskInput{Task: contracts.PublicFileTask{
		SchemaVersion: contracts.Version, File: "tools/hours.py", PreimageSHA256: contracts.SHA256([]byte(source)),
		Instructions: "Review \"rounding\" without changing <ranges> & keep café.\n\tKeep \\ and line breaks.\n",
		CheckSHA256:  contracts.SHA256([]byte("private-verifier-configuration-demo")),
	}, Preimage: source}
}

func projectionFields(t *testing.T, body []byte) map[string]json.RawMessage {
	t.Helper()
	var result map[string]json.RawMessage
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
