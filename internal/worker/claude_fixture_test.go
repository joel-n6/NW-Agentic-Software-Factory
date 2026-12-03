package worker

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestClaudeFixtureRecoversOnlyItsExactLaunchAndResult(t *testing.T) {
	root, request := privateRoot(t), fixture()
	request.Kind = contracts.KindClaudeSmoke
	request.ProfileSHA256 = contracts.SHA256([]byte("isolated Claude fixture"))
	request.OutputLimit = contracts.ClaudeSmokeMinOutput
	want, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	starts := 0
	first := Service{Root: root, Runner: testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in != want {
			t.Fatalf("different initial launch: %+v", in)
		}
		starts++
		return contracts.RunnerObservation{}, errors.New("start reply lost")
	}}}
	if r := mustStart(t, first, request); r.State != contracts.LaunchUnknown || !r.LeaseOccupied {
		t.Fatalf("lost start released lease: %+v", r)
	}
	zero, exit := 0, 0
	result := &contracts.ClaudeFixtureResult{
		ArtifactSHA256: contracts.SHA256([]byte("fixture-answer")),
		Model:          contracts.ClaudeSmokeModel, Protocol: contracts.ClaudeSmokeProtocol,
		HarnessVersion: contracts.ClaudeSmokeVersion, HarnessSHA256: contracts.ClaudeSmokeSHA256,
		ToolCount: &zero, MCPServerCount: &zero, SkillCount: &zero, BuiltinPluginCount: 3,
		RequestCount: 1, MaxOutputTokens: 256,
	}
	probes := 0
	restarted := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in != want {
			t.Fatalf("recovery contacted a different launch: %+v", in)
		}
		probes++
		o := observed(in, contracts.LaunchExited)
		o.ExitCode, o.StopProof = &exit, stopProof()
		o.Claude = &contracts.ClaudeFixtureObservation{ProfileSHA256: request.ProfileSHA256}
		if probes == 2 {
			o.Claude.Result = result
		}
		return o, nil
	}}}
	conflicting := request
	conflicting.ProfileSHA256 = contracts.SHA256([]byte("different profile"))
	_, err = restarted.Start(t.Context(), conflicting)
	assertWorkerCode(t, err, contracts.CodeConflict)
	if r := mustStart(t, restarted, request); r.State != contracts.LaunchUnknown || !r.LeaseOccupied {
		t.Fatalf("unverified success released lease: %+v", r)
	}
	finished := mustObserve(t, restarted, request.Ref)
	if finished.State != contracts.LaunchExited || finished.LeaseOccupied || finished.Observation == nil ||
		finished.Observation.Claude == nil || !reflect.DeepEqual(finished.Observation.Claude.Result, result) {
		t.Fatalf("verified success failed to reconcile: %+v", finished)
	}
	cold := mustStart(t, Service{Root: root, Runner: testRunner{}}, request)
	if !reflect.DeepEqual(cold, finished) || starts != 1 || probes != 2 {
		t.Fatalf("cold replay changed receipt or relaunched: %+v", cold)
	}
}
