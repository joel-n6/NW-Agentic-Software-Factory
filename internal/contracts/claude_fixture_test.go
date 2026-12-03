package contracts

import (
	"testing"
	"time"
)

func TestClaudeFixtureCarriesOnlyItsOfflineProfile(t *testing.T) {
	request := claudeFixtureRequest()
	if err := request.Validate(); err != nil || IsNativeKind(request.Kind) || IsProposalKind(request.Kind) {
		t.Fatalf("offline Claude fixture selected a Codex policy or failed validation: %v", err)
	}
	for name, change := range map[string]func(*LaunchRequest){
		"no profile pin":   func(r *LaunchRequest) { r.ProfileSHA256 = "" },
		"short output cap": func(r *LaunchRequest) { r.OutputLimit = ClaudeSmokeMinOutput - 1 },
		"managed policy":   func(r *LaunchRequest) { r.PolicySHA256 = SHA256([]byte("policy")) },
		"workspace profile": func(r *LaunchRequest) {
			r.Prepared = &PreparedProfile{ManifestSHA256: r.ProfileSHA256, SubjectRevision: "subject", ConfigSHA256: r.ProfileSHA256}
		},
		"public task":    func(r *LaunchRequest) { r.PublicTask = &PublicTaskInput{} },
		"candidate edit": func(r *LaunchRequest) { r.Candidate = &CandidateBinding{} },
		"verifier":       func(r *LaunchRequest) { r.Verification = &CandidateCheck{} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := request
			change(&changed)
			if changed.Validate() == nil {
				t.Fatal("unsupported Claude fixture input accepted")
			}
		})
	}
}

func TestClaudeFixtureResultRequiresMeasuredSuccessAndCleanup(t *testing.T) {
	request := claudeFixtureRequest()
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*RunnerObservation){
		"no result":        func(o *RunnerObservation) { o.Claude.Result = nil },
		"no output proof":  func(o *RunnerObservation) { o.StopProof.StartFenced = false },
		"foreign profile":  func(o *RunnerObservation) { o.Claude.ProfileSHA256 = SHA256([]byte("foreign")) },
		"foreign protocol": func(o *RunnerObservation) { o.Claude.Result.Protocol = "openai-responses" },
		"foreign binary":   func(o *RunnerObservation) { o.Claude.Result.HarnessSHA256 = CodexSmokeSHA256 },
		"foreign model":    func(o *RunnerObservation) { o.Claude.Result.Model = CodexSmokeModel },
		"foreign digest":   func(o *RunnerObservation) { o.Claude.Result.ArtifactSHA256 = SHA256([]byte("other")) },
		"ambiguous tools":  func(o *RunnerObservation) { o.Claude.Result.ToolCount = nil },
		"ambiguous MCP":    func(o *RunnerObservation) { o.Claude.Result.MCPServerCount = nil },
		"enabled skill":    func(o *RunnerObservation) { *o.Claude.Result.SkillCount = 1 },
		"extra plugin":     func(o *RunnerObservation) { o.Claude.Result.BuiltinPluginCount++ },
		"extra request":    func(o *RunnerObservation) { o.Claude.Result.RequestCount++ },
		"extra token cap":  func(o *RunnerObservation) { o.Claude.Result.MaxOutputTokens++ },
		"partial usage":    func(o *RunnerObservation) { o.Claude.Result.Usage.OutputTokens = nil },
		"wrong usage":      func(o *RunnerObservation) { *o.Claude.Result.Usage.InputTokens = 1 },
		"foreign native evidence": func(o *RunnerObservation) {
			o.Native = &NativeObservation{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := claudeFixtureExit(in)
			if err := o.Validate(in); err != nil {
				t.Fatal(err)
			}
			change(&o)
			if o.Validate(in) == nil {
				t.Fatal("unverified Claude fixture result accepted")
			}
		})
	}

	t.Run("failed and stopped launches carry proof without success", func(t *testing.T) {
		o := claudeFixtureExit(in)
		o.Claude.Result = nil
		*o.ExitCode = 1
		if err := o.Validate(in); err != nil {
			t.Fatalf("failure without result refused: %v", err)
		}
		o.State, o.ExitCode = LaunchStopped, nil
		if err := o.Validate(in); err != nil {
			t.Fatalf("stop without result refused: %v", err)
		}
	})

	t.Run("absent usage remains unknown", func(t *testing.T) {
		o := claudeFixtureExit(in)
		o.Claude.Result.Usage = nil
		if err := o.Validate(in); err != nil {
			t.Fatalf("valid evidence with absent usage refused: %v", err)
		}
	})

	t.Run("deterministic launch rejects Claude evidence", func(t *testing.T) {
		noClaude := request
		noClaude.Kind, noClaude.ProfileSHA256 = KindFixture, ""
		foreign, err := noClaude.Invocation()
		if err != nil {
			t.Fatal(err)
		}
		if claudeFixtureExit(foreign).Validate(foreign) == nil {
			t.Fatal("foreign launch accepted Claude evidence")
		}
	})
}

func claudeFixtureRequest() LaunchRequest {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return LaunchRequest{
		SchemaVersion: Version,
		Ref: LaunchRef{
			Scope:  Scope{ProjectID: "project", RepositoryID: "repository", SourceID: "fixture"},
			Run:    RunRef{WorkflowID: "workflow", RunID: "run"},
			StepID: "builder", AttemptID: "attempt", LaunchID: "launch",
		},
		Kind: KindClaudeSmoke, RunnerID: "runner", BootID: "boot",
		IssuedAt: now, Deadline: now.Add(time.Minute), OutputLimit: ClaudeSmokeMinOutput,
		ProfileSHA256: SHA256([]byte("offline Claude profile")),
	}
}

func claudeFixtureExit(in LaunchInvocation) RunnerObservation {
	r := in.Request
	zero, tools, mcp, skills, inputTokens, outputTokens := 0, 0, 0, 0, 11, 4
	return RunnerObservation{
		Ref: r.Ref, RequestDigest: in.RequestDigest, RunnerID: r.RunnerID,
		BootID: r.BootID, UnitName: in.UnitName, InvocationID: "invocation",
		State: LaunchExited, ObservedAt: r.IssuedAt, ExitCode: &zero,
		StopProof: &StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true},
		Output:    OutputSummary{Status: OutputUnknown},
		Claude: &ClaudeFixtureObservation{
			ProfileSHA256: r.ProfileSHA256,
			Result: &ClaudeFixtureResult{
				ArtifactSHA256: SHA256([]byte("fixture-answer")),
				Model:          ClaudeSmokeModel, Protocol: ClaudeSmokeProtocol,
				HarnessVersion: ClaudeSmokeVersion, HarnessSHA256: ClaudeSmokeSHA256,
				ToolCount: &tools, MCPServerCount: &mcp, SkillCount: &skills, BuiltinPluginCount: 3,
				RequestCount: 1, MaxOutputTokens: 256,
				Usage: &ClaudeFixtureUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens},
			},
		},
	}
}
