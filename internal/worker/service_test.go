package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type testRunner struct {
	start   func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
	observe func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
	stop    func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error)
}

func (r testRunner) Start(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.start(ctx, in)
}

func (r testRunner) Observe(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.observe(ctx, in)
}

func (r testRunner) Stop(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return r.stop(ctx, in)
}

func fixture() contracts.LaunchRequest {
	now := time.Now().UTC()
	return contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Kind: contracts.KindFixture,
		Ref: contracts.LaunchRef{
			Scope:  contracts.Scope{ProjectID: "project", RepositoryID: "repository", SourceID: "fixture"},
			Run:    contracts.RunRef{WorkflowID: "workflow-1", RunID: "run-1"},
			StepID: "builder", AttemptID: "attempt-1", LaunchID: "launch-1",
		},
		RunnerID: "fixture-runner", BootID: "boot-1",
		IssuedAt: now, Deadline: now.Add(time.Minute), OutputLimit: 1024, FixtureSeconds: 10,
	}
}

func observed(in contracts.LaunchInvocation, state string) contracts.RunnerObservation {
	return contracts.RunnerObservation{
		Ref: in.Request.Ref, RequestDigest: in.RequestDigest, RunnerID: in.Request.RunnerID,
		BootID: in.Request.BootID, UnitName: in.UnitName, InvocationID: "guest-invocation-1",
		State: state, ObservedAt: time.Now().UTC(), Output: contracts.OutputSummary{Status: contracts.OutputUnknown},
	}
}

func running(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	return observed(in, contracts.LaunchRunning), nil
}

func stopProof() *contracts.StopProof {
	return &contracts.StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true}
}

func privateRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func stepFile(t *testing.T, root string, ref contracts.LaunchRef, name string) string {
	t.Helper()
	key, err := contracts.Digest(stepIdentity{Scope: ref.Scope, Run: ref.Run, StepID: ref.StepID})
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, key, name)
}

func mustStart(t *testing.T, svc Service, req contracts.LaunchRequest) contracts.LaunchReceipt {
	t.Helper()
	receipt, err := svc.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func mustObserve(t *testing.T, svc Service, ref contracts.LaunchRef) contracts.LaunchReceipt {
	t.Helper()
	receipt, err := svc.Observe(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func assertWorkerCode(t *testing.T, err error, code string) {
	t.Helper()
	var failure *contracts.Error
	if !errors.As(err, &failure) || failure.Code != code {
		t.Fatalf("wanted %s, got %v", code, err)
	}
}

func TestAdmissionGuardLeavesExistingReservationRecoverable(t *testing.T) {
	request := fixture()
	rejected := errors.New("connection disabled")
	starts := 0
	guards := 0
	svc := Service{
		Root: privateRoot(t),
		Runner: testRunner{
			start: func(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
				starts++
				return running(ctx, in)
			},
			observe: running,
		},
		GuardReservation: func(_ context.Context, _ contracts.LaunchRequest, reserve func() error) error {
			guards++
			if guards == 1 {
				return reserve()
			}
			return rejected
		},
	}
	first := mustStart(t, svc, request)
	replayed := mustStart(t, svc, request)
	if first.RequestDigest != replayed.RequestDigest || guards != 1 || starts != 1 {
		t.Fatalf("existing launch was readmitted: guards=%d starts=%d", guards, starts)
	}
	request.Ref.Run.RunID = "run-2"
	if _, err := svc.Start(t.Context(), request); !errors.Is(err, rejected) {
		t.Fatalf("fresh admission should be refused: %v", err)
	}
	_, err := svc.Observe(t.Context(), request.Ref)
	assertWorkerCode(t, err, contracts.CodeMissingLineage)
	if starts != 1 || guards != 2 {
		t.Fatalf("a denied launch dispatched: guards=%d starts=%d", guards, starts)
	}
}

func TestLostStartReplyKeepsJournalAndRetryOnlyObserves(t *testing.T) {
	root, request := privateRoot(t), fixture()
	svc := Service{Root: root, Runner: testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		var saved contracts.LaunchInvocation
		var receipt contracts.LaunchReceipt
		if err := jsoninput.Load(stepFile(t, root, request.Ref, intentFile), &saved); err != nil {
			t.Fatal(err)
		}
		if err := jsoninput.Load(stepFile(t, root, request.Ref, receiptFile), &receipt); err != nil {
			t.Fatal(err)
		}
		if saved.RequestDigest != in.RequestDigest || receipt.State != contracts.LaunchPending || !receipt.LeaseOccupied {
			t.Fatal("backend ran before a matching pending intent and lease existed")
		}
		return contracts.RunnerObservation{}, errors.New("transport lost after start")
	}}}
	first := mustStart(t, svc, request)
	if first.State != contracts.LaunchUnknown || !first.LeaseOccupied {
		t.Fatalf("unknown launch dropped its lease: %+v", first)
	}
	// Readback for a local effect can inspect the journal with no configured runner.
	local := Service{Root: root}
	stored, err := local.StoredReceipt(t.Context(), request)
	if err != nil || stored.State != contracts.LaunchUnknown || stored.RequestDigest != first.RequestDigest || !stored.LeaseOccupied {
		t.Fatalf("stored receipt changed unconfirmed lineage: %+v %v", stored, err)
	}
	lock := stepFile(t, root, request.Ref, "lock")
	if err := os.Rename(lock, lock+".held"); err != nil {
		t.Fatal(err)
	}
	if _, err := local.StoredReceipt(t.Context(), request); err == nil {
		t.Fatal("read an exact receipt without its journal lock")
	}
	if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading an exact receipt recreated the journal lock: %v", err)
	}
	if err := os.Rename(lock+".held", lock); err != nil {
		t.Fatal(err)
	}

	// A fresh supervisor with the same private directory reattaches through
	// Observe. A call to Start on this replacement runner would panic.
	restarted := Service{Root: root, Runner: testRunner{observe: running}}
	retry := mustStart(t, restarted, request)
	if retry.State != contracts.LaunchRunning || !retry.LeaseOccupied || retry.Ref != first.Ref ||
		retry.RequestDigest != first.RequestDigest || retry.UnitName != first.UnitName {
		t.Fatalf("same request did not return its pinned launch: %+v", retry)
	}

	conflict := request
	conflict.OutputLimit++
	_, err = local.StoredReceipt(t.Context(), conflict)
	assertWorkerCode(t, err, contracts.CodeConflict)
	_, err = restarted.Start(context.Background(), conflict)
	assertWorkerCode(t, err, contracts.CodeConflict)
	conflict = request
	conflict.Ref.AttemptID, conflict.Ref.LaunchID = "attempt-2", "launch-2"
	_, err = restarted.Start(context.Background(), conflict)
	assertWorkerCode(t, err, contracts.CodeConflict)

	other := request
	other.Ref.StepID = "reviewer"
	separate := mustStart(t, Service{Root: root, Runner: testRunner{start: running}}, other)
	if separate.Ref.StepID != "reviewer" || separate.UnitName == first.UnitName {
		t.Fatalf("separate step did not get separate launch identity: %+v", separate)
	}
}

func TestCancellationWaitsForCurrentProofAndIsDurable(t *testing.T) {
	root, request := privateRoot(t), fixture()
	first := Service{Root: root, Runner: testRunner{start: running, stop: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		var saved contracts.LaunchReceipt
		if err := jsoninput.Load(stepFile(t, root, request.Ref, receiptFile), &saved); err != nil {
			t.Fatal(err)
		}
		if saved.State != contracts.LaunchCancelPending || saved.CancelRequestedAt == nil || !saved.LeaseOccupied {
			t.Fatal("backend stop ran before cancellation was durably recorded")
		}
		return contracts.RunnerObservation{}, errors.New("stop reply lost")
	}}}
	mustStart(t, first, request)
	cancelled, err := first.Stop(context.Background(), request.Ref)
	if err != nil || !cancelled.LeaseOccupied || cancelled.State != contracts.LaunchCancelPending {
		t.Fatalf("unknown stop released the lease: %+v %v", cancelled, err)
	}

	for _, mode := range []string{"main exited", "stale boot", "different invocation", "cgroup present", "start not fenced", "complete"} {
		svc := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			o := observed(in, contracts.LaunchStopped)
			o.StopProof = stopProof()
			switch mode {
			case "main exited":
				o.State, o.StopProof = contracts.LaunchExited, nil
				exit := 0
				o.ExitCode = &exit
			case "stale boot":
				o.BootID = "boot-2"
			case "different invocation":
				o.InvocationID = "guest-invocation-2"
			case "cgroup present":
				o.StopProof.CgroupAbsent = false
			case "start not fenced":
				o.StopProof.StartFenced = false
			}
			return o, nil
		}}}
		r := mustObserve(t, svc, request.Ref)
		if r.CancelRequestedAt == nil || *r.CancelRequestedAt != *cancelled.CancelRequestedAt {
			t.Fatalf("%s changed the prior cancellation time", mode)
		}
		if mode == "complete" {
			if r.State != contracts.LaunchStopped || r.LeaseOccupied || !r.Observation.StopProof.Complete() {
				t.Fatalf("exact stop evidence did not release the lease: %+v", r)
			}
			final := mustStart(t, Service{Root: root, Runner: testRunner{}}, request)
			if final.State != contracts.LaunchStopped || final.LeaseOccupied {
				t.Fatal("late retry changed final stop state")
			}
		} else if r.State != contracts.LaunchCancelPending || !r.LeaseOccupied {
			t.Fatalf("%s falsely proved stop: %+v", mode, r)
		}
	}
}

func TestNativeCancellationRequiresSameCompanionAndAggregateProof(t *testing.T) {
	request := fixture()
	request.Kind = contracts.KindCodexSmoke
	request.ProfileSHA256 = contracts.SHA256([]byte("profile"))
	root := privateRoot(t)
	native := func(in contracts.LaunchInvocation, state string) contracts.RunnerObservation {
		o := observed(in, state)
		o.Native = &contracts.NativeObservation{ProfileSHA256: request.ProfileSHA256,
			CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "gate-invocation-1"}
		return o
	}
	first := Service{Root: root, Runner: testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		return native(in, contracts.LaunchRunning), nil
	}, stop: func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		return contracts.RunnerObservation{}, errors.New("stop reply lost")
	}}}
	mustStart(t, first, request)
	if r, err := first.Stop(t.Context(), request.Ref); err != nil || r.State != contracts.LaunchCancelPending || !r.LeaseOccupied {
		t.Fatalf("lost stop cleared the lease: %+v %v", r, err)
	}
	for _, variant := range []string{"missing companion", "foreign companion", "gate present", "exact"} {
		svc := Service{Root: root, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
			o := native(in, contracts.LaunchStopped)
			o.StopProof, o.Native.CompanionAbsent = stopProof(), true
			switch variant {
			case "missing companion":
				o.Native.CompanionInvocationID = ""
			case "foreign companion":
				o.Native.CompanionInvocationID = "gate-invocation-2"
			case "gate present":
				o.Native.CompanionAbsent = false
			}
			return o, nil
		}}}
		r := mustObserve(t, svc, request.Ref)
		if variant == "exact" {
			if r.LeaseOccupied || r.State != contracts.LaunchStopped {
				t.Fatalf("exact compound proof did not release: %+v", r)
			}
		} else if !r.LeaseOccupied || r.State != contracts.LaunchCancelPending || r.Observation.Native.CompanionInvocationID != "gate-invocation-1" {
			t.Fatalf("%s changed the sealed process pair: %+v", variant, r)
		}
	}
}

func TestDeadlineAndOutputLimitDoNotImplyStop(t *testing.T) {
	root, request := privateRoot(t), fixture()
	after := func() time.Time { return request.Deadline.Add(time.Second) }
	_, err := (Service{Root: root, Runner: testRunner{}, now: after}).Start(context.Background(), request)
	assertWorkerCode(t, err, contracts.CodeExpired)
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expired first start wrote a reservation or opened a runner: %v %v", entries, err)
	}

	mustStart(t, Service{Root: root, Runner: testRunner{start: running}}, request)
	svc := Service{Root: root, now: after, Runner: testRunner{observe: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		o := observed(in, contracts.LaunchExited)
		o.Output = contracts.OutputSummary{Status: contracts.OutputCaptured,
			StdoutBytes: request.OutputLimit, StderrBytes: 1,
			StdoutSHA256: contracts.SHA256([]byte("one")), StderrSHA256: contracts.SHA256([]byte("two"))}
		o.StopProof = stopProof()
		return o, nil
	}}}
	r := mustStart(t, svc, request)
	if r.State != contracts.LaunchUnknown || !r.DeadlineElapsed || !r.LeaseOccupied {
		t.Fatalf("expired or out-of-bound observation released the process lease: %+v", r)
	}
}

func TestSimultaneousExactRequestsDispatchOnlyOnce(t *testing.T) {
	root, request := privateRoot(t), fixture()
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	svc := Service{Root: root, Runner: testRunner{start: func(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-finish:
			return running(ctx, in)
		case <-ctx.Done():
			return contracts.RunnerObservation{}, ctx.Err()
		}
	}, observe: running}}
	type result struct {
		receipt contracts.LaunchReceipt
		err     error
	}
	replies := make(chan result, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	run := func() {
		receipt, err := svc.Start(ctx, request)
		replies <- result{receipt, err}
	}
	go run()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first start never reached runner")
	}
	go run()
	close(finish)
	for range 2 {
		select {
		case got := <-replies:
			if got.err != nil || got.receipt.Ref != request.Ref || got.receipt.State != contracts.LaunchRunning {
				t.Fatalf("concurrent retry did not reattach: %+v %v", got.receipt, got.err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent launch wait did not finish")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("backend started %d times", calls.Load())
	}
}

func TestMissingJournalLineageRefusesReplacement(t *testing.T) {
	root, request := privateRoot(t), fixture()
	mustStart(t, Service{Root: root, Runner: testRunner{start: running}}, request)
	if err := os.Remove(stepFile(t, root, request.Ref, receiptFile)); err != nil {
		t.Fatal(err)
	}
	restarted := Service{Root: root, Runner: testRunner{}}
	_, err := restarted.Start(context.Background(), request)
	assertWorkerCode(t, err, contracts.CodeMissingLineage)
	_, err = restarted.Stop(context.Background(), request.Ref)
	assertWorkerCode(t, err, contracts.CodeMissingLineage)
}

func TestJournalRootExcludesWorktreesAndFinalSymlink(t *testing.T) {
	root := privateRoot(t)
	if err := ValidateRoot(root); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(root, ".git")
	if err := os.WriteFile(gitDir, []byte("gitdir: /elsewhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	assertWorkerCode(t, ValidateRoot(nested), contracts.CodeInvalid)

	link := filepath.Join(privateRoot(t), "journal-link")
	if err := os.Symlink(privateRoot(t), link); err != nil {
		t.Fatal(err)
	}
	assertWorkerCode(t, ValidateRoot(link), contracts.CodeInvalid)
}
