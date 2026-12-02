package worker

import (
	"context"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPrepareAffectsOnlyFirstLaunch(t *testing.T) {
	request := fixture()
	root := privateRoot(t)
	prepared := false
	svc := Service{Root: root, Runner: testRunner{start: func(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if !prepared {
			t.Fatal("runner received a launch before preparation")
		}
		return running(ctx, in)
	}, observe: running}}
	svc.Prepare = func(_ context.Context, _ contracts.LaunchRequest) error {
		return contracts.Reject(contracts.CodeInvalid, "missing staged input")
	}
	if _, err := svc.Start(context.Background(), request); err == nil {
		t.Fatal("fresh request unexpectedly accepted missing inputs")
	}
	if _, err := svc.Observe(context.Background(), request.Ref); err == nil {
		t.Fatal("failed preparation left a durable step reservation")
	}
	svc.Prepare = func(_ context.Context, got contracts.LaunchRequest) error {
		if got.Ref != request.Ref {
			t.Fatal("preparation received another launch")
		}
		prepared = true
		return nil
	}
	started := mustStart(t, svc, request)
	// Reconstruct the command with no access to the original inputs.
	restarted := Service{Root: root, Runner: testRunner{observe: running}}
	restarted.Prepare = func(context.Context, contracts.LaunchRequest) error {
		t.Fatal("duplicate launch tried to prepare inputs again")
		return nil
	}
	retry := mustStart(t, restarted, request)
	if retry.RequestDigest != started.RequestDigest || retry.Observation.InvocationID != started.Observation.InvocationID {
		t.Fatal("duplicate did not reattach the original invocation")
	}
	request.OutputLimit++
	if _, err := restarted.Start(context.Background(), request); err == nil {
		t.Fatal("changed request should conflict before preparation")
	}
}
