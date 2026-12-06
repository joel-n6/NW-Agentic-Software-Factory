package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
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
	if stopped.State != contracts.LaunchStopped || stopped.BrokerRevocationPending || !stopped.BrokerRevocationConfirmed || stopped.LeaseOccupied ||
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
	if stopped.State != contracts.LaunchStopped || stopped.CancelRequestedAt == nil || stopped.BrokerRevocationPending ||
		!stopped.BrokerRevocationConfirmed || calls != 3 {
		t.Fatalf("terminal guest retry did not reconcile the broker: %+v", stopped)
	}
	// Reconcile a terminal receipt written by an older binary before the
	// definitive acknowledgment was part of the journal contract.
	prior, err := openJournal(t.Context(), service.Root, req.Ref, journalWrite)
	if err != nil {
		t.Fatal(err)
	}
	stopped.BrokerRevocationConfirmed = false
	err = prior.save(stopped)
	prior.close()
	if err != nil {
		t.Fatal(err)
	}
	_, err = restarted.StoredReceipt(t.Context(), req)
	assertWorkerCode(t, err, contracts.CodeUnknown)
	if recovered := mustObserve(t, restarted, req.Ref); !recovered.BrokerRevocationConfirmed || calls != 4 {
		t.Fatal("historical stop proof was treated as confirmation without an independent broker acknowledgment")
	}
}

func TestBrokerAcknowledgementSurvivesUnconfirmedGuestStopAndRestart(t *testing.T) {
	req, auth := brokerStopRequest(t)
	root := privateRoot(t)
	brokerCalls, guestStops := 0, 0
	runner := brokerStopRunner{
		testRunner: testRunner{
			start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				return brokerObservation(in, contracts.LaunchRunning), nil
			},
			stop: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				guestStops++
				var saved contracts.LaunchReceipt
				if err := jsoninput.Load(stepFile(t, root, in.Request.Ref, receiptFile), &saved); err != nil ||
					!saved.BrokerRevocationConfirmed || saved.BrokerRevocationPending {
					t.Fatalf("guest stop ran before the acknowledgment was durable: %+v %v", saved, err)
				}
				if guestStops == 1 {
					return contracts.RunnerObservation{}, errors.New("synthetic unknown guest stop")
				}
				return brokerObservation(in, contracts.LaunchStopped), nil
			},
		},
		revoke: func(context.Context, contracts.LaunchRef) error {
			brokerCalls++
			if brokerCalls != 1 {
				return errors.New("synthetic broker unavailable after first acknowledgment")
			}
			return nil
		},
	}
	first := Service{Root: root, Runner: runner, Authorize: authorizeWith(&auth)}
	mustStart(t, first, req)
	pending, err := first.Stop(t.Context(), req.Ref)
	if err != nil || pending.State != contracts.LaunchCancelPending || !pending.LeaseOccupied ||
		!pending.BrokerRevocationConfirmed || pending.BrokerRevocationPending {
		t.Fatalf("guest uncertainty lost the broker acknowledgment: %+v %v", pending, err)
	}
	restarted := Service{Root: root, Runner: runner}
	stopped, err := restarted.Stop(t.Context(), req.Ref)
	if err != nil || stopped.State != contracts.LaunchStopped || stopped.LeaseOccupied || !stopped.BrokerRevocationConfirmed ||
		stopped.BrokerRevocationPending || brokerCalls != 1 || guestStops != 2 {
		t.Fatalf("restart reopened the broker operation or failed to release the proved lease: %+v %v", stopped, err)
	}
}

func TestConcurrentBrokerFailureDoesNotDowngradeAnAcknowledgement(t *testing.T) {
	req, auth := brokerStopRequest(t)
	var brokerCalls, guestStops atomic.Int32
	firstRevocation, secondRevocation, firstGuest := make(chan struct{}), make(chan struct{}), make(chan struct{})
	gate := func(ctx context.Context, wait <-chan struct{}) error {
		select {
		case <-wait:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	runner := brokerStopRunner{
		testRunner: testRunner{
			start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				return brokerObservation(in, contracts.LaunchRunning), nil
			},
			stop: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				if guestStops.Add(1) == 1 {
					close(firstGuest)
					return contracts.RunnerObservation{}, errors.New("synthetic first guest outcome unconfirmed")
				}
				return brokerObservation(in, contracts.LaunchStopped), nil
			},
		},
		revoke: func(ctx context.Context, _ contracts.LaunchRef) error {
			if brokerCalls.Add(1) == 1 {
				close(firstRevocation)
				return gate(ctx, secondRevocation)
			}
			close(secondRevocation)
			if err := gate(ctx, firstGuest); err != nil {
				return err
			}
			return errors.New("synthetic late broker failure")
		},
	}
	service := Service{Root: privateRoot(t), Runner: runner, Authorize: authorizeWith(&auth)}
	mustStart(t, service, req)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := service.Stop(ctx, req.Ref)
		result <- err
	}()
	if err := gate(ctx, firstRevocation); err != nil {
		t.Fatal(err)
	}
	observed, err := service.Observe(ctx, req.Ref)
	if firstErr := <-result; firstErr != nil {
		t.Fatal(firstErr)
	}
	if err != nil || observed.State != contracts.LaunchStopped || observed.LeaseOccupied ||
		!observed.BrokerRevocationConfirmed || brokerCalls.Load() != 2 || guestStops.Load() != 2 {
		t.Fatalf("late broker failure downgraded the acknowledged cancellation: %+v %v", observed, err)
	}
}
