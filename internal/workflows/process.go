package workflows

import (
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	ProcessFixtureWorkflow = "factory.process-fixture.v1"
	ProcessStatusQuery     = "process-status"
	CancelProcessSignal    = "cancel-process"
	ReconcileProcessSignal = "reconcile-process"
	StartProcessActivity   = "factory.start-process.v1"
	ObserveProcessActivity = "factory.observe-process.v1"
	StopProcessActivity    = "factory.stop-process.v1"
)

const processPollInterval = 2 * time.Second

// ProcessFixture owns one immutable launch. The scheduled Activity arguments
// record its identity and deadline before the external worker can act.
func ProcessFixture(ctx workflow.Context, in contracts.FixtureInput) (contracts.ProcessResult, error) {
	m := in.Manifest
	if err := m.Validate(in.Enrollment, m.IssuedAt); err != nil {
		return contracts.ProcessResult{}, rejected(err)
	}
	digest, err := contracts.Digest(m)
	if err != nil || digest != in.RequestDigest || !m.ExecuteWorker {
		return contracts.ProcessResult{}, rejected(contracts.Reject(contracts.CodeConflict, "invalid admitted process fixture input"))
	}
	info := workflow.GetInfo(ctx)
	parent := info.ParentWorkflowExecution
	if in.Admission == nil || parent == nil || parent.ID != in.Enrollment.WorkflowID() ||
		parent.ID != in.Admission.WorkflowID || parent.RunID == "" || parent.RunID != in.Admission.RunID ||
		info.TaskQueueName != in.Enrollment.PollQueue(in.InstallationID) || info.WorkflowExecution.ID != m.WorkflowID() ||
		(info.FirstRunID != "" && info.FirstRunID != info.WorkflowExecution.RunID) {
		return contracts.ProcessResult{}, rejected(contracts.Reject(contracts.CodeConflict, "process fixture is outside its pinned initial admission"))
	}
	run := contracts.RunRef{WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID}
	progress := contracts.ProcessProgress{Call: in.ProcessCall(run, workflow.Now(ctx).UTC()), State: "STARTING"}
	if err := workflow.SetQueryHandler(ctx, ProcessStatusQuery, func() (contracts.ProcessProgress, error) {
		return progress, nil
	}); err != nil {
		return contracts.ProcessResult{}, err
	}
	// Signal payloads are checked against the admitted digest in addition to
	// the operator command targeting the exact workflow and run IDs.
	cancel := workflow.GetSignalChannel(ctx, CancelProcessSignal)
	reconcile := workflow.GetSignalChannel(ctx, ReconcileProcessSignal)
	requested := false
	manual := false
	sealed := false
	requestCancel := func(value string) {
		if value == in.RequestDigest && !sealed {
			requested, manual, progress.CancellationRequested = true, true, true
			progress.State = "CANCEL_REQUESTED"
		}
	}
	workflow.Go(ctx, func(ctx workflow.Context) {
		for {
			selector := workflow.NewSelector(ctx)
			selector.AddReceive(cancel, func(c workflow.ReceiveChannel, more bool) {
				var value string
				if more && c.Receive(ctx, &value) {
					requestCancel(value)
				}
			})
			selector.AddReceive(reconcile, func(c workflow.ReceiveChannel, more bool) {
				var value string
				if more && c.Receive(ctx, &value) && value == in.RequestDigest && !sealed {
					manual = true
				}
			})
			selector.Select(ctx)
		}
	})
	activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 20 * time.Second, ScheduleToCloseTimeout: 50 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: 3 * time.Second, MaximumAttempts: 3},
	})
	observe := func(activity string) bool {
		var receipt contracts.LaunchReceipt
		err := workflow.ExecuteActivity(activityCtx, activity, progress.Call).Get(activityCtx, &receipt)
		// A recorded signal can be ready in the same Workflow Task as the
		// Activity result, before the standing signal reader has run.
		var signal string
		for cancel.ReceiveAsync(&signal) {
			requestCancel(signal)
		}
		if err != nil || progress.Call.CheckReceipt(receipt) != nil {
			progress.State = "UNKNOWN"
			return false
		}
		progress.Receipt = &receipt
		switch {
		case !receipt.LeaseOccupied && requested:
			progress.State = "STOPPED"
			return true
		case !receipt.LeaseOccupied:
			progress.State = "FAILED"
			if receipt.State == contracts.LaunchExited && receipt.Observation.ExitCode != nil && *receipt.Observation.ExitCode == 0 {
				progress.State = "SUCCEEDED"
			}
			return true
		case requested:
			progress.State = "CANCEL_REQUESTED"
		case receipt.State == contracts.LaunchRunning:
			progress.State = "RUNNING"
		default:
			progress.State = "UNKNOWN"
		}
		return false
	}
	terminal := observe(StartProcessActivity)
	for i := 0; !terminal && i < contracts.ProcessPollLimit &&
		workflow.Now(ctx).Before(progress.Call.Request.Deadline.Add(15*time.Second)); i++ {
		if !manual {
			if _, err := workflow.AwaitWithTimeout(ctx, processPollInterval, func() bool { return manual }); err != nil {
				return contracts.ProcessResult{}, err
			}
		}
		// A stop is idempotent and records the bounded cancellation request.
		// Do not schedule another start after the first Activity exhausts retries.
		manual = false
		if requested {
			terminal = observe(StopProcessActivity)
		} else {
			terminal = observe(ObserveProcessActivity)
		}
	}
	for !terminal {
		// Park without timer history growth. A later authorized signal may
		// reconcile this exact lease. Missing proof remains UNKNOWN.
		progress.State = "UNKNOWN"
		if err := workflow.Await(ctx, func() bool { return manual }); err != nil {
			return contracts.ProcessResult{}, err
		}
		manual = false
		if requested {
			terminal = observe(StopProcessActivity)
		} else {
			terminal = observe(ObserveProcessActivity)
		}
	}
	sealed = true
	result := contracts.ProcessResult{Progress: progress}
	if progress.State != "SUCCEEDED" {
		return result, nil
	}
	doc := contracts.EvidenceDocument{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: in.RequestDigest, BaseRevision: m.BaseRevision,
		AttemptID: contracts.ProcessAttempt, Message: m.Message, Run: run, Process: &progress}
	var artifact contracts.Artifact
	if err := workflow.ExecuteActivity(activityCtx, WriteEvidenceActivity, contracts.EvidenceWrite{
		EvidenceRoot: in.Enrollment.EvidenceRoot, Document: doc,
	}).Get(activityCtx, &artifact); err != nil {
		progress.State = "FAILED"
		result.Progress = progress
		return result, nil
	}
	result.Artifact = &artifact
	return result, nil
}
