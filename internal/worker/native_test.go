package worker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestEscapedDraftRepairIntentRemainsRecoverable(t *testing.T) {
	root := privateRoot(t)
	request, authorization := managedRequest(t)
	digest := contracts.SHA256([]byte("reviewed evidence"))
	base := "#" + strings.Repeat("<", 4092) + "\n"
	prior := "#" + strings.Repeat(">", 4092) + "\n"
	request.Kind = contracts.KindPublicTaskCodex
	request.FixtureSeconds = 0
	request.Ref.StepID, request.Ref.AttemptID, request.Ref.LaunchID = "builder-repair", "two", "public-file"
	request.PublicTask = &contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "minutes.py",
			Instructions: strings.Repeat("&", contracts.MaxPublicTaskInstructions), PreimageSHA256: contracts.SHA256([]byte(base)), CheckSHA256: digest},
		Preimage: base, Repair: &contracts.PublicTaskRepair{Reason: contracts.RepairDraftFeedback, CandidateRevision: "draft",
			EvidenceSHA256: digest, PriorSHA256: contracts.SHA256([]byte(prior)), Prior: prior,
			Correction: strings.Repeat("<", contracts.MaxMessage)},
	}
	want, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	authorization.RequestSHA256 = want.RequestDigest
	original := Service{Root: root, Authorize: authorizeWith(&authorization), Runner: testRunner{
		start: func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			return contracts.RunnerObservation{}, errors.New("synthetic lost reply")
		},
	}}
	uncertain := mustStart(t, original, request)
	path := stepFile(t, root, request.Ref, intentFile)
	if info, err := os.Stat(path); err != nil || info.Size() <= jsoninput.MaxBytes {
		t.Fatalf("test requires an oversized escaped intent: %v", err)
	}
	if uncertain.State != contracts.LaunchUnknown || !uncertain.LeaseOccupied {
		t.Fatalf("lost reply did not preserve the launch lease: %+v", uncertain)
	}
	probes := 0
	restarted := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, got contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		probes++
		if got.RequestDigest != want.RequestDigest || got.Request.PublicTask.Repair.Correction != request.PublicTask.Repair.Correction {
			t.Fatal("reconciliation changed the owner inputs")
		}
		out := observed(got, contracts.LaunchRunning)
		out.Native = &contracts.NativeObservation{ProfileSHA256: got.Request.ProfileSHA256,
			CompanionUnit: got.CompanionUnit(), CompanionInvocationID: "original-companion",
			Prepared: got.Request.Prepared, FilesVerified: true}
		return out, nil
	}}}
	retry := mustStart(t, restarted, request)
	if probes != 1 || retry.State != contracts.LaunchRunning || retry.RequestDigest != want.RequestDigest {
		t.Fatalf("exact retry did not recover its original launch: %+v", retry)
	}
	files := t.TempDir()
	save := func(name string, value any) string {
		t.Helper()
		file := filepath.Join(files, name)
		data, err := json.Marshal(value)
		if err != nil || len(data) <= jsoninput.MaxBytes {
			t.Fatalf("expected oversized escaped input: %d %v", len(data), err)
		}
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	var loaded contracts.LaunchRequest
	if err := jsoninput.LoadLaunchRequest(save("request.json", request), &loaded); err != nil {
		t.Fatal(err)
	}
	var projected contracts.PublicTaskInput
	if err := jsoninput.LoadPublicTask(save("projection.json", request.PublicTask), &projected); err != nil {
		t.Fatal(err)
	}
	if *projected.Repair != *request.PublicTask.Repair {
		t.Fatal("projection input changed the approved correction")
	}
	request.PublicTask.Repair.Reason = contracts.RepairOwnerRevision
	request.PublicTask.Repair.Correction = ""
	if err := jsoninput.LoadLaunchRequest(save("legacy.json", request), &loaded); err == nil {
		t.Fatal("legacy worker request bypassed its original 64 KiB limit")
	}
}
