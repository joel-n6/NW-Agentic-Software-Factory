package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestNativeLostStartReplyReattachesToSameProfileAndCompanion(t *testing.T) {
	root, request := privateRoot(t), fixture()
	request.Kind = contracts.KindCodexSmoke
	request.ProfileSHA256 = contracts.SHA256([]byte("synthetic fixture profile"))
	want, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}

	first := Service{Root: root, Runner: testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		var intent contracts.LaunchInvocation
		if err := jsoninput.Load(stepFile(t, root, request.Ref, intentFile), &intent); err != nil {
			t.Fatal(err)
		}
		if in != want || intent != want {
			t.Fatal("native start ran without its exact profile-bound intent")
		}
		return contracts.RunnerObservation{}, errors.New("native start reply lost")
	}}}
	uncertain := mustStart(t, first, request)
	if uncertain.State != contracts.LaunchUnknown || !uncertain.LeaseOccupied {
		t.Fatalf("lost native reply released the lease: %+v", uncertain)
	}

	probes := 0
	restarted := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in != want {
			t.Fatalf("retry observed a different launch: %+v", in)
		}
		probes++
		o := observed(in, contracts.LaunchRunning)
		o.Native = &contracts.NativeObservation{
			ProfileSHA256: in.Request.ProfileSHA256, CompanionUnit: in.CompanionUnit(),
			CompanionInvocationID: "original-companion",
		}
		if probes == 2 {
			exitCode := 0
			o.State, o.ExitCode, o.StopProof = contracts.LaunchExited, &exitCode, stopProof()
			o.Native.CompanionAbsent = true
			o.Native.Result = &contracts.NativeResult{
				ArtifactSHA256: contracts.SHA256([]byte("synthetic result")),
				Model:          contracts.CodexSmokeModel, UsageSource: "synthetic", InputTokens: 12, OutputTokens: 4,
			}
		}
		return o, nil
	}}}
	running := mustStart(t, restarted, request)
	if running.State != contracts.LaunchRunning || !running.LeaseOccupied ||
		running.Observation == nil || running.Observation.Native == nil ||
		running.Observation.Native.CompanionInvocationID != "original-companion" {
		t.Fatalf("native retry did not observe its original units: %+v", running)
	}
	conflicting := request
	conflicting.ProfileSHA256 = contracts.SHA256([]byte("different fixture profile"))
	_, err = restarted.Start(t.Context(), conflicting)
	assertWorkerCode(t, err, contracts.CodeConflict)
	if probes != 1 {
		t.Fatal("the conflicting profile reached the runner")
	}

	finished := mustStart(t, restarted, request)
	if finished.State != contracts.LaunchExited || finished.LeaseOccupied ||
		finished.Observation == nil || finished.Observation.Native == nil || finished.Observation.Native.Result == nil {
		t.Fatalf("matching native completion failed to reconcile the lease: %+v", finished)
	}
	replayed := mustStart(t, Service{Root: root, Runner: testRunner{}}, request)
	if replayed.LeaseOccupied || replayed.RequestDigest != want.RequestDigest ||
		replayed.Observation == nil || replayed.Observation.Native == nil || replayed.Observation.Native.Result == nil ||
		*replayed.Observation.Native.Result != *finished.Observation.Native.Result {
		t.Fatalf("terminal replay lost native completion evidence: %+v", replayed)
	}
}
