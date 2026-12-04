package worker

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestFenceNoDispatchWinsAgainstPreparedStartAndDoesNotHoldCapacity(t *testing.T) {
	root := privateRoot(t)
	enrollCapacity(t, root, 2, 1, 1)
	ref := capacityRequest("project-a", "fenced")
	id, err := JournalID(root)
	if err != nil {
		t.Fatal(err)
	}
	proof := NoDispatch{Ref: ref.Ref, CallSHA256: contracts.SHA256([]byte("exact call")), JournalID: id}
	prepared, release := make(chan struct{}), make(chan struct{})
	svc := Service{Root: root, Runner: testRunner{start: func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		return contracts.RunnerObservation{}, errors.New("fenced launch dispatched")
	}}, Prepare: func(ctx context.Context, _ contracts.LaunchRequest) error {
		close(prepared)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	start := make(chan error, 1)
	go func() {
		_, err := svc.Start(t.Context(), ref)
		start <- err
	}()
	<-prepared
	got, err := svc.FenceNoDispatch(t.Context(), proof)
	close(release)
	if err != nil || got == nil || *got != proof {
		t.Fatalf("failed to fence an in-flight preparation: %+v %v", got, err)
	}
	assertWorkerCode(t, <-start, contracts.CodeMissingLineage)
	restarted := Service{Root: root, Runner: testRunner{start: running, observe: running}}
	if got, err := restarted.StoredNoDispatch(t.Context(), proof); err != nil || got != proof {
		t.Fatalf("read-only fence lookup differed after restart: %+v %v", got, err)
	}
	if got, err := restarted.FenceNoDispatch(t.Context(), proof); err != nil || got == nil || *got != proof {
		t.Fatalf("fence replay differed after restart: %+v %v", got, err)
	}
	changed := proof
	changed.CallSHA256 = contracts.SHA256([]byte("different call"))
	_, err = restarted.FenceNoDispatch(t.Context(), changed)
	assertWorkerCode(t, err, contracts.CodeConflict)
	_, err = restarted.StoredNoDispatch(t.Context(), changed)
	assertWorkerCode(t, err, contracts.CodeConflict)
	missing := proof
	missing.Ref = capacityRequest("project-a", "never-dispatched").Ref
	if _, err := restarted.StoredNoDispatch(t.Context(), missing); err == nil {
		t.Fatal("missing reservation was reported as an existing fence")
	}
	if _, err := os.Lstat(stepFile(t, root, missing.Ref, noDispatchFile)); !os.IsNotExist(err) {
		t.Fatal("historical lookup reserved a missing worker step")
	}
	mustStart(t, restarted, capacityRequest("project-a", "other"))
}

func TestFenceNoDispatchDoesNotReplaceAnExistingOrPartialReservation(t *testing.T) {
	root := privateRoot(t)
	id, err := JournalID(root)
	if err != nil {
		t.Fatal(err)
	}
	req := fixture()
	service := Service{Root: root, Runner: testRunner{start: running}}
	mustStart(t, service, req)
	proof := NoDispatch{Ref: req.Ref, CallSHA256: contracts.SHA256([]byte("exact call")), JournalID: id}
	for _, name := range []string{"", intentFile} {
		if name != "" {
			if err := os.Remove(stepFile(t, root, req.Ref, name)); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := service.FenceNoDispatch(t.Context(), proof); err != nil || got != nil {
			t.Fatalf("claimed no dispatch over existing reservation: %+v %v", got, err)
		}
	}
	if _, err := service.Stop(t.Context(), req.Ref); err == nil {
		t.Fatal("missing intent became clean stop proof")
	}
}
