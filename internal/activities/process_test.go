package activities

import (
	"context"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type activitySupervisor struct {
	calls int
}

func (a *activitySupervisor) Start(_ context.Context, _ contracts.LaunchRequest) (contracts.LaunchReceipt, error) {
	a.calls++
	return contracts.LaunchReceipt{}, nil
}
func (a *activitySupervisor) Observe(_ context.Context, _ contracts.LaunchRef) (contracts.LaunchReceipt, error) {
	a.calls++
	return contracts.LaunchReceipt{}, nil
}
func (a *activitySupervisor) Stop(_ context.Context, _ contracts.LaunchRef) (contracts.LaunchReceipt, error) {
	a.calls++
	return contracts.LaunchReceipt{}, nil
}

func TestProcessActivityBindsRouteScopeQueueAndJournalBeforeEffects(t *testing.T) {
	worker := &activitySupervisor{}
	target := contracts.WorkerTarget{RunnerID: "runner-a", BootID: "boot-a", JournalID: contracts.SHA256([]byte("root-a"))}
	scope := contracts.Scope{ProjectID: "project", RepositoryID: "one", SourceID: "native"}
	in := contracts.FixtureInput{
		Enrollment: contracts.Enrollment{Worker: &target, TaskQueue: "queue"},
		Manifest:   contracts.Manifest{Scope: scope, DelaySeconds: 10, ExecuteWorker: true},
	}
	call := in.ProcessCall(contracts.RunRef{WorkflowID: "workflow-a", RunID: "run-a"}, time.Now().UTC())
	currentJournal := target.JournalID
	a := ProcessFixture{Worker: worker, Target: &target, Scope: scope, TaskQueue: "queue",
		JournalID: func() (string, error) { return currentJournal, nil }}
	badScope := call
	badScope.Request.Ref.Scope.RepositoryID = "other"
	badQueue := call
	badQueue.TaskQueue = "other"
	stale := call
	stale.Target.BootID, stale.Request.BootID = "old-boot", "old-boot"
	for _, invalid := range []contracts.ProcessCall{badScope, badQueue, stale} {
		for _, method := range []func(context.Context, contracts.ProcessCall) (contracts.LaunchReceipt, error){a.Start, a.Observe, a.Stop} {
			if _, err := method(t.Context(), invalid); err == nil {
				t.Fatal("unbound process operation reached the worker")
			}
		}
	}
	currentJournal = contracts.SHA256([]byte("replacement-root"))
	if _, err := a.Start(t.Context(), call); err == nil || worker.calls != 0 {
		t.Fatal("replaced journal could dispatch")
	}
	currentJournal = target.JournalID
	if _, err := a.Start(t.Context(), call); err != nil || worker.calls != 1 {
		t.Fatalf("exact enrolled worker call did not reach the adapter: %v", err)
	}
}
