package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func unverified(in contracts.LaunchInvocation) contracts.RunnerObservation {
	o := brokerObservation(in, contracts.LaunchRunning)
	o.Native.FilesVerified = false
	return o
}

// The guest can ask for its dispatch as soon as it verifies its files. A
// broker that arrives during Start must see the confirmed running receipt.
func TestBrokerDispatchWaitsForConfirmedStart(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("broker dispatch requires a non-root controller")
	}
	req, auth := brokerStopRequest(t)
	in, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(privateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	arrived, admitted := make(chan struct{}), make(chan error, 1)
	starts, observes := 0, 0
	runner := testRunner{
		start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			starts++
			go func() {
				close(arrived)
				id, err := JournalID(root)
				if err == nil {
					binding := DispatchBinding{StateRoot: root, JournalSHA256: id, RequestSHA256: in.RequestDigest}
					err = binding.WithBrokerDispatch(t.Context(), uint32(os.Geteuid()), req.Ref, req.ProfileSHA256, req.Deadline, nil, nil, func() error { return nil })
				}
				admitted <- err
			}()
			<-arrived
			return unverified(in), nil
		},
		observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			observes++
			select {
			case err := <-admitted:
				admitted <- err
				t.Errorf("broker read an unconfirmed launch: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			switch observes {
			case 1:
				return unverified(in), nil
			case 2:
				return contracts.RunnerObservation{}, errors.New("synthetic lost reply")
			}
			o := brokerObservation(in, contracts.LaunchRunning)
			o.HeartbeatAt = &o.ObservedAt
			return o, nil
		},
	}
	started := mustStart(t, Service{Root: root, Runner: runner, Authorize: authorizeWith(&auth)}, req)
	if started.State != contracts.LaunchRunning || started.RequestDigest != in.RequestDigest || starts != 1 || observes != 3 {
		t.Fatalf("start did not confirm one launch: %+v starts=%d observes=%d", started, starts, observes)
	}
	select {
	case err := <-admitted:
		if err != nil {
			t.Fatalf("broker refused a confirmed running launch: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not finish after the step lock was released")
	}
}

func TestBrokerStartKeepsUnconfirmedLaunchUnknown(t *testing.T) {
	req, auth := brokerStopRequest(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observes := 0
	runner := testRunner{
		start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			return unverified(in), nil
		},
		observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			if observes++; observes == 2 {
				cancel()
			}
			return unverified(in), nil
		},
	}
	got, err := (Service{Root: privateRoot(t), Runner: runner, Authorize: authorizeWith(&auth)}).Start(ctx, req)
	if err != nil || got.State != contracts.LaunchUnknown || !got.LeaseOccupied || got.Observation != nil || observes != 2 {
		t.Fatalf("unconfirmed launch was not retained as unknown: %+v %v observes=%d", got, err, observes)
	}
}
