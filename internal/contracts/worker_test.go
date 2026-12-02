package contracts

import (
	"testing"
	"time"
)

func TestDeterministicLaunchRetainsOriginalCanonicalIdentity(t *testing.T) {
	original := `{"schema_version":1,"ref":{"scope":{"project_id":"project","repository_id":"repo","source_id":"fixture"},"run":{"workflow_id":"workflow","run_id":"run"},"step_id":"step","attempt_id":"attempt","launch_id":"launch"},"kind":"deterministic-fixture","runner_id":"runner","boot_id":"boot","issued_at":"2026-12-01T00:00:00Z","deadline":"2026-12-01T00:01:00Z","output_limit":1024,"fixture_seconds":4}`
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	request := LaunchRequest{
		SchemaVersion: Version,
		Ref: LaunchRef{
			Scope:  Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "fixture"},
			Run:    RunRef{WorkflowID: "workflow", RunID: "run"},
			StepID: "step", AttemptID: "attempt", LaunchID: "launch",
		},
		Kind: KindFixture, RunnerID: "runner", BootID: "boot",
		IssuedAt: now, Deadline: now.Add(time.Minute), OutputLimit: 1024, FixtureSeconds: 4,
	}
	got, err := request.Invocation()
	if err != nil || got.RequestDigest != SHA256([]byte(original)) {
		t.Fatalf("deterministic request identity changed: %+v %v", got, err)
	}
	request.ProfileSHA256 = SHA256([]byte("smoke profile"))
	if _, err := request.Invocation(); err == nil {
		t.Fatal("deterministic fixture accepted an unexpected native profile")
	}
	request.Kind = KindCodexSmoke
	native, err := request.Invocation()
	if err != nil || native.RequestDigest == got.RequestDigest || native.UnitName != got.UnitName {
		t.Fatalf("native profile failed to distinguish the request without changing its launch key: %+v %v", native, err)
	}
}
