package contracts

import (
	"testing"
	"time"
)

func TestCandidateCheckBindsScopeAndVerdict(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	builder := LaunchRef{Scope: Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "fixture"},
		Run: RunRef{WorkflowID: "workflow", RunID: "run"}, StepID: "builder", AttemptID: "one", LaunchID: "one"}
	verifier := builder
	verifier.StepID = "verifier"
	sum := SHA256([]byte("fixture"))
	check := CandidateCheck{Builder: builder, EnrollmentSHA256: sum, BaseRevision: "base",
		CandidateRevision: "candidate", TreeObjectID: "tree", SourceSHA256: sum, CheckSHA256: sum}
	req := LaunchRequest{SchemaVersion: Version, Ref: verifier, Kind: KindFixture, RunnerID: "runner", BootID: "boot",
		IssuedAt: now, Deadline: now.Add(time.Minute), OutputLimit: 4096, PolicySHA256: sum, Verification: &check}
	launch, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	exit := 0
	digest, err := Digest(check)
	if err != nil {
		t.Fatal(err)
	}
	observation := RunnerObservation{State: LaunchExited, ExitCode: &exit,
		Output:       OutputSummary{StdoutSHA256: sum},
		StopProof:    &StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true},
		Verification: &CandidateCheckResult{BindingSHA256: digest, Verdict: "failed", ObservedSHA256: sum}}
	if err := observation.validateVerification(launch); err != nil {
		t.Fatal(err)
	}
	observation.Verification.FailureReason = PythonStdoutLimit
	if observation.validateVerification(launch) == nil {
		t.Fatal("fixed-function verifier accepted CLI overflow evidence")
	}
	observation.Verification.FailureReason = ""
	observation.Verification.Verdict = "passed"
	observation.Verification.ObservedSHA256 = ""
	if observation.validateVerification(launch) == nil {
		t.Fatal("exit code alone accepted as a pass")
	}
	observation.Verification.ObservedSHA256 = sum
	exit = 1
	if observation.validateVerification(launch) == nil {
		t.Fatal("failing status accepted as a pass")
	}
	check.Builder.Scope.RepositoryID = "peer"
	if req.Validate() == nil {
		t.Fatal("foreign builder scope accepted")
	}
}

func TestDeliveryOutputLimitReasonRequiresRejectedFileCheck(t *testing.T) {
	for _, tc := range []struct {
		name, stage, file, outcome, reason string
		valid                              bool
	}{
		{"rejected file check", DeliveryVerify, "minutes.py", DeliveryRejected, PythonStdoutLimit, true},
		{"legacy rejection", DeliveryVerify, "", DeliveryRejected, "", true},
		{"fixed function check", DeliveryVerify, "", DeliveryRejected, PythonStdoutLimit, false},
		{"passing check", DeliveryVerify, "minutes.py", DeliveryAccepted, PythonStdoutLimit, false},
		{"stopped check", DeliveryVerify, "minutes.py", DeliveryStopped, PythonStdoutLimit, false},
		{"review rejection", DeliveryReview, "minutes.py", DeliveryRejected, PythonStdoutLimit, false},
		{"unknown reason", DeliveryVerify, "minutes.py", DeliveryRejected, "unconfirmed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := DeliveryCall{Stage: tc.stage, File: tc.file, Candidate: "reviewed-candidate"}
			digest, err := Digest(call)
			if err != nil {
				t.Fatal(err)
			}
			result := DeliveryStageResult{CallSHA256: digest, Candidate: call.Candidate, Outcome: tc.outcome,
				EvidenceSHA256: SHA256([]byte("worker receipt")), FailureReason: tc.reason}
			if err := call.CheckResult(result); (err == nil) != tc.valid {
				t.Fatalf("accepted = %v, want %v: %v", err == nil, tc.valid, err)
			}
		})
	}
}
