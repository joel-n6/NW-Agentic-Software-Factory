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
	exit := 1
	digest, err := Digest(check)
	if err != nil {
		t.Fatal(err)
	}
	observation := RunnerObservation{State: LaunchExited, ExitCode: &exit,
		StopProof:    &StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true},
		Verification: &CandidateCheckResult{BindingSHA256: digest, Verdict: "failed"}}
	if err := observation.validateVerification(launch); err != nil {
		t.Fatal(err)
	}
	observation.Verification.Verdict = "passed"
	if observation.validateVerification(launch) == nil {
		t.Fatal("failing status accepted as a pass")
	}
	check.Builder.Scope.RepositoryID = "peer"
	if req.Validate() == nil {
		t.Fatal("foreign builder scope accepted")
	}
}
