package workflows_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestProcessRetryKeepsAnExactLaunchAfterActivityTimeout(t *testing.T) {
	env, in, store := processTest(t)
	var first contracts.ProcessCall
	var calls atomic.Int32
	start := func(_ context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		if calls.Add(1) == 1 {
			first = call
			return contracts.LaunchReceipt{}, temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)
		}
		if first != call {
			return contracts.LaunchReceipt{}, contracts.Reject(contracts.CodeConflict, "retry proposed a replacement launch")
		}
		return processReceipt(call, true), nil
	}
	env.RegisterActivityWithOptions(start, activity.RegisterOptions{Name: workflows.StartProcessActivity})
	env.ExecuteWorkflow(processTestParent, in)
	result := processResult(t, env)
	if calls.Load() != 2 || result.Progress.State != "SUCCEEDED" || result.Progress.Call != first || result.Artifact == nil {
		t.Fatalf("original launch was not reconciled: %+v, attempts=%d", result, calls.Load())
	}
	admitted := contracts.Admission{SchemaVersion: contracts.Version, Scope: in.Manifest.Scope,
		Run: result.Progress.Call.Request.Ref.Run, EpochID: in.Manifest.EpochID, TaskID: in.Manifest.TaskID,
		SubmissionID: in.Manifest.SubmissionID, AttemptID: contracts.ProcessAttempt, RequestDigest: in.RequestDigest, Artifact: result.Artifact}
	doc, err := store.Read(t.Context(), admitted)
	if err != nil || doc.Process == nil || doc.Process.Receipt.LeaseOccupied {
		t.Fatalf("evidence lacks stopped process: %+v, %v", doc, err)
	}
}

func TestProcessCancelSuppressesLateSuccess(t *testing.T) {
	env, in, _ := processTest(t)
	start := func(_ context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		return processReceipt(call, true), nil
	}
	env.RegisterActivityWithOptions(start, activity.RegisterOptions{Name: workflows.StartProcessActivity})
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == workflows.StartProcessActivity {
			_ = env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.CancelProcessSignal, "different-admitted-digest")
			_ = env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.CancelProcessSignal, in.RequestDigest)
		}
	})
	env.ExecuteWorkflow(processTestParent, in)
	result := processResult(t, env)
	if result.Progress.State != "STOPPED" || !result.Progress.CancellationRequested || result.Artifact != nil ||
		result.Progress.Receipt.LeaseOccupied || result.Progress.Receipt.State != contracts.LaunchExited {
		t.Fatalf("cancellation was replaced by late success: %+v", result)
	}
}

func TestProcessParksUnknownUntilExactReconciliation(t *testing.T) {
	env, in, _ := processTest(t)
	var starts, stops atomic.Int32
	var partitioned atomic.Bool
	partitioned.Store(true)
	env.RegisterActivityWithOptions(func(_ context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		starts.Add(1)
		return processReceipt(call, false), nil
	}, activity.RegisterOptions{Name: workflows.StartProcessActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		return processReceipt(call, false), nil
	}, activity.RegisterOptions{Name: workflows.ObserveProcessActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		stops.Add(1)
		if partitioned.Load() {
			return processReceipt(call, false), nil
		}
		receipt := processReceipt(call, true)
		receipt.State = contracts.LaunchStopped
		receipt.Observation.State = contracts.LaunchStopped
		receipt.Observation.ExitCode = nil
		return receipt, nil
	}, activity.RegisterOptions{Name: workflows.StopProcessActivity})
	env.RegisterDelayedCallback(func() {
		_ = env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.CancelProcessSignal, in.RequestDigest)
	}, 3*time.Second)
	var parked contracts.ProcessProgress
	env.RegisterDelayedCallback(func() {
		value, err := env.QueryWorkflowByID(in.Manifest.WorkflowID(), workflows.ProcessStatusQuery)
		if err != nil || value.Get(&parked) != nil {
			t.Error("cannot read quarantined state")
		}
		partitioned.Store(false)
		_ = env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.ReconcileProcessSignal, in.RequestDigest)
	}, 120*time.Second)
	env.ExecuteWorkflow(processTestParent, in)
	result := processResult(t, env)
	if parked.State != "UNKNOWN" || !parked.CancellationRequested || parked.Receipt == nil || !parked.Receipt.LeaseOccupied ||
		starts.Load() != 1 || stops.Load() < 2 || result.Progress.State != "STOPPED" || result.Artifact != nil {
		t.Fatalf("invalid recovery across uncertainty: parked=%+v final=%+v starts=%d stops=%d", parked, result, starts.Load(), stops.Load())
	}
}

func processTest(t *testing.T) (*testsuite.TestWorkflowEnvironment, contracts.FixtureInput, evidence.Store) {
	t.Helper()
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	e, m := fixtureInputs("repo-a", store.Root, time.Hour)
	e.Worker = &contracts.WorkerTarget{RunnerID: "worker-a", BootID: "boot-a", JournalID: contracts.SHA256([]byte("private-journal"))}
	e.TaskQueue = contracts.ExpectedWorkerTaskQueue(e.EvidenceRoot, e.Scope, *e.Worker)
	m.ExecuteWorker = true
	digest, err := contracts.Digest(m)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(e)
	env.RegisterWorkflowWithOptions(workflows.ProcessFixture, workflow.RegisterOptions{Name: workflows.ProcessFixtureWorkflow})
	registerActivity(env, e.EvidenceRoot, store)
	return env, contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: digest}, store
}

func processReceipt(call contracts.ProcessCall, terminal bool) contracts.LaunchReceipt {
	req := call.Request
	in, _ := req.Invocation()
	r := contracts.LaunchReceipt{SchemaVersion: contracts.Version, Ref: req.Ref, RequestDigest: in.RequestDigest,
		RunnerID: req.RunnerID, BootID: req.BootID, UnitName: in.UnitName, Deadline: req.Deadline,
		CheckedAt: req.IssuedAt.Add(time.Second), LeaseOccupied: !terminal, State: contracts.LaunchUnknown}
	if terminal {
		zero := 0
		r.State = contracts.LaunchExited
		r.Observation = &contracts.RunnerObservation{Ref: req.Ref, RequestDigest: in.RequestDigest, RunnerID: req.RunnerID,
			BootID: req.BootID, UnitName: in.UnitName, InvocationID: "observed-invocation", State: r.State, ObservedAt: r.CheckedAt,
			ExitCode: &zero, StopProof: &contracts.StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true},
			Output: contracts.OutputSummary{Status: contracts.OutputUnknown}}
	}
	return r
}

func processResult(t *testing.T, env *testsuite.TestWorkflowEnvironment) contracts.ProcessResult {
	t.Helper()
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result contracts.ProcessResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

// The harness gives the real child its enrolled parent identity and reads its
// typed outcome without waiting out the complete admission epoch.
func processTestParent(ctx workflow.Context, in contracts.FixtureInput) (contracts.ProcessResult, error) {
	parent := workflow.GetInfo(ctx).WorkflowExecution
	in.Admission = &contracts.RunRef{WorkflowID: parent.ID, RunID: parent.RunID}
	ctx = workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowID: in.Manifest.WorkflowID(), TaskQueue: in.Enrollment.TaskQueue,
	})
	var result contracts.ProcessResult
	err := workflow.ExecuteChildWorkflow(ctx, workflows.ProcessFixtureWorkflow, in).Get(ctx, &result)
	return result, err
}

func TestProcessRejectsDirectWorkflowWithoutEnrolledParent(t *testing.T) {
	env, in, _ := processTest(t)
	in.Admission = &contracts.RunRef{WorkflowID: in.Enrollment.WorkflowID(), RunID: "fabricated-parent"}
	env.ExecuteWorkflow(workflows.ProcessFixture, in)
	var app *temporal.ApplicationError
	if err := env.GetWorkflowError(); !errors.As(err, &app) || app.Type() != contracts.CodeConflict {
		t.Fatalf("direct workflow was not rejected at parent binding: %v", err)
	}
}
