package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestManagedAuthorizationAndCapacitySurviveUnknownAndRestart(t *testing.T) {
	root := privateRoot(t)
	first, allowFirst := managedRequest(t)
	second, allowSecond := managedRequest(t)
	second.Ref.StepID = "later-step"
	secondInvocation, err := second.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	allowSecond.RequestSHA256 = secondInvocation.RequestDigest

	limits := CapacityLimits{SchemaVersion: contracts.Version, Host: 1,
		Projects: []ProjectCapacity{{ProjectID: first.Ref.Scope.ProjectID, Limit: 1}}}
	pin, err := limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := EnrollCapacity(t.Context(), root, limits); err != nil {
		t.Fatal(err)
	}
	requireUnreserved := func(request contracts.LaunchRequest) {
		t.Helper()
		dir := filepath.Dir(stepFile(t, root, request.Ref, intentFile))
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("denied admission changed the step reservation: %v", err)
		}
	}

	foreignAllow := allowFirst
	foreignAllow.RequestSHA256 = allowSecond.RequestSHA256
	service := Service{Root: root, CapacitySHA256: pin, Runner: testRunner{}, Authorize: authorizeWith(&foreignAllow)}
	_, err = service.Start(t.Context(), first)
	assertWorkerCode(t, err, contracts.CodeInvalid)
	requireUnreserved(first)

	service.Authorize = authorizeWith(&allowFirst)
	service.Runner = testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in.Authorization == nil || *in.Authorization != allowFirst {
			t.Fatal("runner received a different authorization")
		}
		return contracts.RunnerObservation{}, errors.New("synthetic start reply lost")
	}}
	unknown := mustStart(t, service, first)
	if unknown.State != contracts.LaunchUnknown || !unknown.LeaseOccupied ||
		unknown.Authorization == nil || *unknown.Authorization != allowFirst {
		t.Fatalf("uncertain managed start lost its slot or authorization: %+v", unknown)
	}

	restarted := Service{Root: root, CapacitySHA256: pin, Runner: testRunner{}, Authorize: authorizeWith(&allowSecond)}
	_, err = restarted.Start(t.Context(), second)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	requireUnreserved(second)

	// Recovery of the original launch uses durable authority even when no
	// current grant is available. The slot only releases with exact stop proof.
	restarted.Authorize = nil
	restarted.Runner = testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if in.Authorization == nil || *in.Authorization != allowFirst {
			t.Fatal("recovery lost the original authorization")
		}
		result := observed(in, contracts.LaunchExited)
		code := 0
		result.ExitCode, result.StopProof = &code, stopProof()
		result.Native = &contracts.NativeObservation{ProfileSHA256: in.Request.ProfileSHA256,
			CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "original-companion", CompanionAbsent: true,
			Prepared: in.Request.Prepared, FilesVerified: true}
		return result, nil
	}}
	terminal := mustStart(t, restarted, first)
	if terminal.State != contracts.LaunchExited || terminal.LeaseOccupied ||
		terminal.Authorization == nil || *terminal.Authorization != allowFirst {
		t.Fatalf("exact terminal proof did not release the original slot: %+v", terminal)
	}

	restarted.Authorize = authorizeWith(&allowSecond)
	restarted.Runner = testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		result := observed(in, contracts.LaunchRunning)
		result.Native = &contracts.NativeObservation{ProfileSHA256: in.Request.ProfileSHA256,
			CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "second-companion",
			Prepared: in.Request.Prepared, FilesVerified: true}
		return result, nil
	}}
	if admitted := mustStart(t, restarted, second); admitted.State != contracts.LaunchRunning || !admitted.LeaseOccupied ||
		admitted.Authorization == nil || *admitted.Authorization != allowSecond {
		t.Fatalf("verified terminal receipt did not free capacity for the next exact grant: %+v", admitted)
	}
}
