package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type brokerStopRunner struct {
	testRunner
	revoke func(context.Context, contracts.LaunchRef) error
}

func (r brokerStopRunner) RevokeCredentialBroker(ctx context.Context, ref contracts.LaunchRef) error {
	return r.revoke(ctx, ref)
}

func brokerStopRequest(t *testing.T) (contracts.LaunchRequest, contracts.LaunchAuthorization) {
	t.Helper()
	req, auth := managedRequest(t)
	req.Kind, req.FixtureSeconds, req.CredentialBroker = contracts.KindReviewedCodex, 0, true
	in, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	auth.RequestSHA256 = in.RequestDigest
	return req, auth
}

func brokerObservation(in contracts.LaunchInvocation, state string) contracts.RunnerObservation {
	o := observed(in, state)
	o.Native = &contracts.NativeObservation{
		Prepared: in.Request.Prepared, ProfileSHA256: in.Request.ProfileSHA256,
		CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "fixture-gate",
		FilesVerified: true,
	}
	if state != contracts.LaunchRunning {
		o.StopProof = stopProof()
		o.Native.CompanionAbsent = true
	}
	return o
}

func TestBrokerCancellationRetainsProofUntilIndependentAcknowledgement(t *testing.T) {
	req, auth := brokerStopRequest(t)
	calls, guestStops := 0, 0
	var service Service
	runner := brokerStopRunner{
		testRunner: testRunner{
			start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				return brokerObservation(in, contracts.LaunchRunning), nil
			},
			stop: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				guestStops++
				return brokerObservation(in, contracts.LaunchStopped), nil
			},
		},
		revoke: func(ctx context.Context, ref contracts.LaunchRef) error {
			calls++
			if ref != req.Ref {
				t.Fatal("broker got a different launch")
			}
			held, err := service.StoredReceipt(ctx, req)
			if err != nil || held.CancelRequestedAt == nil || !held.BrokerRevocationPending {
				t.Fatalf("broker called while worker lock was held or without durably recording the cancel: %+v %v", held, err)
			}
			if calls <= 2 {
				return errors.New("synthetic lost broker response")
			}
			return nil
		},
	}
	service = Service{Root: privateRoot(t), Runner: runner, Authorize: authorizeWith(&auth)}
	if initial := mustStart(t, service, req); initial.State != contracts.LaunchRunning {
		t.Fatalf("fixture did not start: %+v", initial)
	}
	pending, err := service.Stop(t.Context(), req.Ref)
	if err != nil || pending.State != contracts.LaunchCancelPending || !pending.LeaseOccupied || !pending.BrokerRevocationPending ||
		guestStops != 1 || calls != 1 {
		t.Fatalf("lost acknowledgment blocked cleanup or released the lease: %+v %v", pending, err)
	}
	// A new controller process can open the original journal. A normal
	// observe retries revocation before allowing even genuine guest proof
	// to release the lease.
	restarted := Service{Root: service.Root, Runner: runner, Authorize: authorizeWith(&auth)}
	pending = mustObserve(t, restarted, req.Ref)
	if pending.State != contracts.LaunchCancelPending || !pending.BrokerRevocationPending || !pending.LeaseOccupied ||
		guestStops != 2 || calls != 2 {
		t.Fatalf("normal observe released active lease after another lost acknowledgment: %+v", pending)
	}
	if r := mustStart(t, restarted, req); !r.BrokerRevocationPending || !r.LeaseOccupied || calls != 2 {
		t.Fatal("start retry resumed work before broker cancellation completed")
	}
	stopped := mustObserve(t, restarted, req.Ref)
	if stopped.State != contracts.LaunchStopped || stopped.BrokerRevocationPending || stopped.LeaseOccupied ||
		stopped.Observation == nil || !stopped.Observation.StopProof.Complete() || guestStops != 3 || calls != 3 {
		t.Fatalf("acknowledged cancellation did not retain both proofs: %+v", stopped)
	}
	if r, err := restarted.Stop(t.Context(), req.Ref); err != nil || r.State != contracts.LaunchStopped || calls != 3 {
		t.Fatal("retry of independently closed cancellation should use durable terminal evidence")
	}
}

func TestBrokerCancellationOfTerminalWorkerStillRequiresAcknowledgement(t *testing.T) {
	req, auth := brokerStopRequest(t)
	calls := 0
	runner := brokerStopRunner{
		testRunner: testRunner{
			start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				return brokerObservation(in, contracts.LaunchExited), nil
			},
		},
		revoke: func(_ context.Context, ref contracts.LaunchRef) error {
			if ref != req.Ref {
				t.Fatal("broker got a different launch")
			}
			calls++
			if calls < 3 {
				return errors.New("synthetic broker unavailable")
			}
			return nil
		},
	}
	service := Service{Root: privateRoot(t), Runner: runner, Authorize: authorizeWith(&auth)}
	if initial := mustStart(t, service, req); initial.State != contracts.LaunchExited || initial.LeaseOccupied {
		t.Fatalf("fixture did not reach a clean exit: %+v", initial)
	}
	_, err := service.Stop(t.Context(), req.Ref)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	_, err = service.StoredReceipt(t.Context(), req)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	_, err = service.Start(t.Context(), req)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	_, err = service.Observe(t.Context(), req.Ref)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	restarted := Service{Root: service.Root, Runner: runner}
	stopped := mustObserve(t, restarted, req.Ref)
	if stopped.State != contracts.LaunchStopped || stopped.CancelRequestedAt == nil || stopped.BrokerRevocationPending || calls != 3 {
		t.Fatalf("terminal guest retry did not reconcile the broker: %+v", stopped)
	}
}
