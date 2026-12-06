package contracts

import (
	"testing"
	"time"
)

func TestNativeEffectiveProfileRequiresObservedLimits(t *testing.T) {
	zero, disabled := 0, false
	effective := NativeProfileReadback{
		HarnessVersion: CodexSmokeVersion, HarnessSHA256: CodexSmokeSHA256, Model: CodexSmokeModel,
		DeclaredUpstream: "https://api.openai.com/v1", ApprovalPolicy: "never", Sandbox: "read-only",
		SkillAliases: []string{"factory-review", "project-review"}, NetworkAccess: &disabled,
		HooksDisabled: true, ShellDisabled: true, ExtensionsDisabled: true,
		RequestRetries: &zero, StreamRetries: &zero, UnboundedConnectionRetries: &disabled,
		Route: NativeEffectRoute{Protocol: "openai-responses", Transport: "http", Upstream: "http://127.0.0.1:1234/v1", AuthMode: "synthetic-bearer", Authority: "loopback"},
		MCP:   NativeMCPDenyAll{Mode: "disabled", Servers: []string{}, Tools: []string{}, Schemas: []string{}, Resources: []string{}},
	}
	if !effective.valid(CodexSmokeModel) {
		t.Fatal("complete observed limits refused")
	}
	for name, change := range map[string]func(*NativeProfileReadback){
		"unmeasured network access":     func(e *NativeProfileReadback) { e.NetworkAccess = nil },
		"unmeasured request retries":    func(e *NativeProfileReadback) { e.RequestRetries = nil },
		"unmeasured stream retries":     func(e *NativeProfileReadback) { e.StreamRetries = nil },
		"unmeasured connection retries": func(e *NativeProfileReadback) { e.UnboundedConnectionRetries = nil },
		"different executable":          func(e *NativeProfileReadback) { e.HarnessSHA256 = SHA256([]byte("other")) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := effective
			change(&changed)
			if changed.valid(CodexSmokeModel) {
				t.Fatal("incomplete or different effective profile accepted")
			}
		})
	}
}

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

func TestProviderCompletionMatchesPinnedModel(t *testing.T) {
	if !MatchesProviderModel(CodexSmokeModel, CodexSmokeModel+"-2026-11-20") ||
		!MatchesProviderModel(PublicTaskLunaModel, PublicTaskLunaModel) ||
		MatchesProviderModel(PublicTaskLunaModel, CodexSmokeModel) ||
		MatchesProviderModel(CodexSmokeModel, PublicTaskLunaModel) ||
		MatchesProviderModel(PublicTaskLunaModel, PublicTaskLunaModel+"-2026-11-20") {
		t.Fatal("provider completion model does not match its measured request")
	}
}
