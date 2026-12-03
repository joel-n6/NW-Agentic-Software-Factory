package lima

import (
	"encoding/base64"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPythonCheckSeparatesExpectationsAndObservations(t *testing.T) {
	check := &contracts.PythonCLICheck{
		SchemaVersion: contracts.Version, File: "tools/standalone.py",
		Cases: []contracts.PythonCLICase{
			{Args: []string{"--convert"}, Stdin: "5\n", ExpectedStdout: "private-reference\n"},
			{Args: []string{"--convert"}, Stdin: "invalid\n", ExpectedExit: 2},
		},
	}
	recipe, err := renderPythonCheck(check, guestRecipe)
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := check.Digest()
	payload := strings.SplitN(strings.SplitN(recipe, "candidate_check_inputs_b64=", 2)[1], "\n", 2)[0]
	input, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || !strings.Contains(string(input), "/fixture/program/tools/standalone.py") ||
		!strings.Contains(string(input), "--convert") || !strings.Contains(recipe, pin) ||
		strings.Contains(string(input), "expected") || strings.Contains(recipe, "private-reference") {
		t.Fatalf("unexpected check projection: %s (%v)", input, err)
	}
	if got := (Runner{}).ExpectedCandidateCheckSHA256(); got != CandidateCheckSHA256() {
		t.Fatal("legacy check digest changed")
	}
	if got := (Runner{PythonCheck: check}).ExpectedCandidateCheckSHA256(); got != pin {
		t.Fatal("configured check digest is unavailable")
	}

	correct := base64.StdEncoding.EncodeToString([]byte("private-reference\n"))
	for _, example := range []struct {
		name, frame string
		pass, valid bool
	}{
		{"exact output and exits", `[{"exit":0,"stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, true, true},
		{"wrong exit", `[{"exit":0,"stdout":"` + correct + `"},{"exit":0,"stdout":""}]`, false, true},
		{"wrong output", `[{"exit":0,"stdout":"eAo="},{"exit":2,"stdout":""}]`, false, true},
		{"claimed verdict", `{"verdict":"passed"}`, false, false},
		{"missing exit", `[{"stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, false, false},
		{"duplicate result", `[{"exit":0,"stdout":"","stdout":"` + correct + `"},{"exit":2,"stdout":""}]`, false, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			passed, err := matchesPythonCheck([]byte(example.frame), check)
			if passed != example.pass || (err == nil) != example.valid {
				t.Fatalf("unexpected observation classification: pass %v, err %v", passed, err)
			}
		})
	}
}

func TestPythonCheckV2ReadbackOfOutputLimit(t *testing.T) {
	check := &contracts.PythonCLICheck{
		SchemaVersion: contracts.PythonCLICheckOutputLimitVersion, File: "command.py",
		Cases: []contracts.PythonCLICase{{ExpectedStdout: "answer\n"}},
	}
	pin, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := renderPythonCheck(check, guestRecipe)
	if err != nil || !strings.Contains(recipe, pythonCheckV2Source) || strings.Contains(recipe, pythonCheckSource) {
		t.Fatalf("version 2 did not select the overflow-reporting verifier: %v", err)
	}
	legacy := *check
	legacy.SchemaVersion = contracts.Version
	oldPin, err := legacy.Digest()
	if err != nil || oldPin == pin || contracts.SHA256([]byte(pythonCheckRecipe(&legacy))) !=
		"a05197c170e134ce8fa5010f1ba7962ac96f5cf7a484c9181678133d197d0b2c" {
		t.Fatalf("previous check version did not retain its distinct definition and script pin: %v", err)
	}
	unknown := *check
	unknown.SchemaVersion++
	if _, err := unknown.Digest(); err == nil {
		t.Fatal("unrecognized verifier version accepted")
	}

	req := launchFixture(t).Request
	req.Ref.StepID, req.FixtureSeconds, req.OutputLimit = "verifier", 0, contracts.MaxPythonObservation
	req.PolicySHA256 = strings.Repeat("a", 64)
	builder := req.Ref
	builder.StepID = "builder"
	req.Verification = &contracts.CandidateCheck{
		Builder: builder, EnrollmentSHA256: req.PolicySHA256, BaseRevision: "base",
		CandidateRevision: "candidate", TreeObjectID: "tree", SourceSHA256: req.PolicySHA256,
		CheckSHA256: pin, File: check.File,
	}
	in, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	binding, err := contracts.Digest(*req.Verification)
	if err != nil {
		t.Fatal(err)
	}
	frame := func(body string) map[string]string {
		values := exitResponse(in)
		values["exit_code"] = "0"
		values["truncated"] = "false"
		values["candidate_check_binding"] = binding
		values["candidate_cli_output_0"] = base64.StdEncoding.EncodeToString([]byte(body))
		values["stdout_bytes"] = strconv.Itoa(len(body))
		values["stdout_sha256"] = contracts.SHA256([]byte(body))
		return values
	}
	const overflow = `{"failure":"stdout_limit","observed_bytes":257}` + "\n"
	values := frame(overflow)
	got, err := observationForCheck(in, values, time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "failed" ||
		got.Verification.FailureReason != contracts.PythonStdoutLimit {
		t.Fatalf("did not get a verified candidate rejection: %+v %v", got, err)
	}
	if _, _, err := classifyPythonCheck([]byte(overflow), &legacy); err == nil {
		t.Fatal("the older check accepted version 2 evidence")
	}
	got, err = observationForCheck(in, frame(`[{"exit":0,"stdout":"YW5zd2VyCg=="}]`), time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "passed" || got.Verification.FailureReason != "" {
		t.Fatalf("could not read an ordinary passing check: %+v %v", got, err)
	}
	asCandidateStdout := base64.StdEncoding.EncodeToString([]byte(overflow))
	got, err = observationForCheck(in, frame(`[{"exit":0,"stdout":"`+asCandidateStdout+`"}]`), time.Now().UTC(), check)
	if err != nil || got.Verification == nil || got.Verification.Verdict != "failed" || got.Verification.FailureReason != "" {
		t.Fatalf("candidate stdout was mistaken for verifier metadata: %+v %v", got, err)
	}
	for _, contents := range []string{
		`{"failure":"stdout_limit","observed_bytes":256}`,
		`{"failure":"stdout_limit","observed_bytes":257,"observed_bytes":257}`,
		`{"failure":"stdout_limit","observed_bytes":257,"stdout":"fixture"}`,
		`{"failure":"stdout_limit"}`,
		`{"failure":"signal","observed_bytes":257}`,
		`[{"exit":-9,"stdout":""}]`,
		`[]`,
	} {
		if _, err := observationForCheck(in, frame(contents), time.Now().UTC(), check); err == nil {
			t.Errorf("accepted inconsistent verifier frame %s", contents)
		}
	}
	for _, change := range []struct{ field, value string }{
		{"output", "unknown"}, {"truncated", "true"}, {"stdout_bytes", "1"},
		{"stdout_sha256", req.PolicySHA256}, {"exit_code", "2"}, {"cgroup_absent", "false"},
		{"candidate_check_binding", req.PolicySHA256}, {"candidate_cli_output_0", ""},
	} {
		t.Run(change.field, func(t *testing.T) {
			bad := maps.Clone(values)
			bad[change.field] = change.value
			if _, err := observationForCheck(in, bad, time.Now().UTC(), check); err == nil {
				t.Fatal("accepted a mismatched capture as an observed failure")
			}
		})
	}
}
