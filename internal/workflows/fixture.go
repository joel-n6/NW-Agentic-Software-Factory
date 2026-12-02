// Package workflows owns deterministic fixture coordination. External writes
// happen only through the evidence activity.
package workflows

import (
	"errors"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	AdmissionWorkflow     = "factory.admission.v1"
	FixtureWorkflow       = "factory.fixture.v1"
	SubmitUpdate          = "submit"
	StatusQuery           = "status"
	AdmissionListQuery    = "admissions"
	WriteEvidenceActivity = "factory.write-evidence.v1"
)

// EnrollmentInput is immutable bootstrap context, also checked against the
// first history event during enrollment reconciliation.
type EnrollmentInput struct {
	Enrollment     contracts.Enrollment `json:"enrollment"`
	NamespaceID    string               `json:"namespace_id"`
	InstallationID string               `json:"installation_id,omitempty"`
}

type AdmissionListItem struct {
	Manifest  contracts.Manifest  `json:"manifest"`
	Admission contracts.Admission `json:"admission"`
}

type AdmissionListResult struct {
	Items     []AdmissionListItem `json:"items"`
	NextAfter string              `json:"next_after,omitempty"`
}

type StatusResult struct {
	Admission contracts.Admission `json:"admission"`
	Error     *contracts.Error    `json:"error,omitempty"`
}

func rejected(err error) error {
	var coded *contracts.Error
	if errors.As(err, &coded) {
		return temporal.NewNonRetryableApplicationError(coded.Message, coded.Code, nil)
	}
	return temporal.NewNonRetryableApplicationError(err.Error(), contracts.CodeInvalid, nil)
}

// Admission holds a bounded ledger in Temporal history, not a second task DB.
// A record is reserved before yielding to child dispatch, so concurrent updates
// and a lost client reply cannot dispatch another copy of the same submission.
func Admission(ctx workflow.Context, in EnrollmentInput) error {
	e := in.Enrollment
	if !matchesInstalledQueue(ctx, e, in.InstallationID) {
		return rejected(contracts.Reject(contracts.CodeConflict, "admission is outside its installed task queue"))
	}
	if err := e.Validate(workflow.Now(ctx)); err != nil {
		return rejected(err)
	}
	records := make(map[string]*contracts.Admission)
	manifests := make(map[string]contracts.Manifest)
	inFlight := 0
	lookup := func(m contracts.Manifest) (contracts.Admission, error) {
		if err := m.Validate(e, m.IssuedAt); err != nil {
			return contracts.Admission{}, rejected(err)
		}
		digest, err := contracts.Digest(m)
		if err != nil {
			return contracts.Admission{}, rejected(err)
		}
		r, ok := records[m.SubmissionID]
		if !ok {
			return contracts.Admission{}, rejected(contracts.Reject(contracts.CodeMissingLineage, "submission has no admission record"))
		}
		if r.RequestDigest != digest {
			return contracts.Admission{}, rejected(contracts.Reject(contracts.CodeConflict, "submission identity already has different input"))
		}
		return *r, nil
	}
	if err := workflow.SetQueryHandler(ctx, StatusQuery, func(m contracts.Manifest) (StatusResult, error) {
		a, err := lookup(m)
		if err != nil {
			var app *temporal.ApplicationError
			if errors.As(err, &app) {
				return StatusResult{Error: contracts.Reject(app.Type(), app.Message())}, nil
			}
			return StatusResult{}, err
		}
		return StatusResult{Admission: a}, nil
	}); err != nil {
		return err
	}
	if err := workflow.SetQueryHandler(ctx, AdmissionListQuery, func(after string) (AdmissionListResult, error) {
		page := AdmissionListResult{Items: make([]AdmissionListItem, 0, contracts.OperatorPageSize)}
		for _, id := range workflow.DeterministicKeys(records) {
			if id <= after {
				continue
			}
			if len(page.Items) == contracts.OperatorPageSize {
				page.NextAfter = page.Items[len(page.Items)-1].Admission.SubmissionID
				break
			}
			page.Items = append(page.Items, AdmissionListItem{Manifest: manifests[id], Admission: *records[id]})
		}
		return page, nil
	}); err != nil {
		return err
	}
	validate := func(m contracts.Manifest) error {
		if err := m.Validate(e, workflow.Now(ctx)); err != nil {
			return rejected(err)
		}
		if r, ok := records[m.SubmissionID]; ok {
			digest, err := contracts.Digest(m)
			if err != nil {
				return rejected(err)
			}
			if r.RequestDigest != digest {
				return rejected(contracts.Reject(contracts.CodeConflict, "submission identity already has different input"))
			}
		} else if len(records) >= contracts.MaxAdmissions {
			return rejected(contracts.Reject(contracts.CodeInvalid, "fixture admission capacity reached"))
		}
		return nil
	}
	err := workflow.SetUpdateHandlerWithOptions(ctx, SubmitUpdate, func(ctx workflow.Context, m contracts.Manifest) (contracts.Admission, error) {
		// Validation also runs here: another update may have run after validation.
		if err := validate(m); err != nil {
			return contracts.Admission{}, err
		}
		if _, exists := records[m.SubmissionID]; exists {
			return lookup(m)
		}
		digest, err := contracts.Digest(m)
		if err != nil {
			return contracts.Admission{}, rejected(err)
		}
		r := &contracts.Admission{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
			TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: digest, AttemptID: "fixture-1",
			State: "ADMITTED", Run: contracts.RunRef{WorkflowID: m.WorkflowID()}}
		if m.DeliverCandidate {
			r.AttemptID = contracts.DeliveryAttemptID
		}
		records[m.SubmissionID] = r
		manifests[m.SubmissionID] = m
		inFlight++
		options := workflow.ChildWorkflowOptions{
			WorkflowID: r.Run.WorkflowID, TaskQueue: e.PollQueue(in.InstallationID),
			WorkflowIDReusePolicy:    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			ParentClosePolicy:        enums.PARENT_CLOSE_POLICY_TERMINATE,
			WorkflowExecutionTimeout: 3 * time.Minute,
		}
		name := FixtureWorkflow
		input := contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: digest, InstallationID: in.InstallationID}
		if m.ExecuteWorker || m.DeliverCandidate {
			parent := workflow.GetInfo(ctx).WorkflowExecution
			input.Admission = &contracts.RunRef{WorkflowID: parent.ID, RunID: parent.RunID}
			name = ProcessFixtureWorkflow
			if m.DeliverCandidate {
				name = DeliveryWorkflow
			}
			// An unknown lease can wait for an explicit reconciliation. The
			// launch itself still has a fixed process deadline.
			options.WorkflowExecutionTimeout = 0
		}
		childCtx := workflow.WithChildOptions(ctx, options)
		future := workflow.ExecuteChildWorkflow(childCtx, name, input)
		var execution workflow.Execution
		if err := future.GetChildWorkflowExecution().Get(ctx, &execution); err != nil {
			inFlight--
			r.State, r.Reason = "UNKNOWN", "child start was not confirmed; reconciliation required"
			return *r, nil
		}
		r.Run.RunID = execution.RunID
		r.State = "RUNNING"
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer func() { inFlight-- }()
			if m.DeliverCandidate {
				var result contracts.DeliveryResult
				if err := future.Get(ctx, &result); err != nil || result.Progress.Validate(input, r.Run) != nil ||
					(result.Evidence != nil) != (result.Progress.State == "SUCCEEDED") {
					r.State, r.Reason = "UNKNOWN", "delivery ended without accepted stage proof"
					return
				}
				r.Delivery, r.Artifact, r.State = &result.Progress, result.Evidence, result.Progress.State
				return
			}
			if m.ExecuteWorker {
				var outcome contracts.ProcessResult
				if err := future.Get(ctx, &outcome); err != nil {
					r.State, r.Reason = "UNKNOWN", "process workflow ended without accepted worker proof"
					return
				}
				if outcome.Progress.Validate(input, r.Run) != nil || (outcome.Progress.State == "SUCCEEDED" && outcome.Artifact == nil) {
					r.State, r.Reason = "UNKNOWN", "process outcome differs from its admitted launch"
					return
				}
				r.Process, r.Artifact, r.State = &outcome.Progress, outcome.Artifact, outcome.Progress.State
				return
			}
			var artifact contracts.Artifact
			if err := future.Get(ctx, &artifact); err != nil {
				r.State, r.Reason = "FAILED", "fixture failed; inspect its pinned Temporal history"
				return
			}
			r.Artifact, r.State = &artifact, "SUCCEEDED"
		})
		return *r, nil
	}, workflow.UpdateHandlerOptions{Validator: validate})
	if err != nil {
		return err
	}
	if err := workflow.Sleep(ctx, e.ExpiresAt.Sub(workflow.Now(ctx))); err != nil {
		return err
	}
	return workflow.Await(ctx, func() bool { return inFlight == 0 && workflow.AllHandlersFinished(ctx) })
}

// Fixture models only a deterministic wait and idempotent local evidence write.
// It does not launch a process, run Git hooks, call a model or modify a target.
func Fixture(ctx workflow.Context, in contracts.FixtureInput) (contracts.Artifact, error) {
	if !matchesInstalledQueue(ctx, in.Enrollment, in.InstallationID) {
		return contracts.Artifact{}, rejected(contracts.Reject(contracts.CodeConflict, "fixture is outside its installed task queue"))
	}
	if err := in.Manifest.Validate(in.Enrollment, in.Manifest.IssuedAt); err != nil {
		return contracts.Artifact{}, rejected(err)
	}
	digest, err := contracts.Digest(in.Manifest)
	if err != nil || digest != in.RequestDigest {
		return contracts.Artifact{}, rejected(contracts.Reject(contracts.CodeConflict, "fixture input digest differs"))
	}
	if err := workflow.Sleep(ctx, time.Duration(in.Manifest.DelaySeconds)*time.Second); err != nil {
		return contracts.Artifact{}, err
	}
	info := workflow.GetInfo(ctx)
	m := in.Manifest
	doc := contracts.EvidenceDocument{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: in.RequestDigest, BaseRevision: m.BaseRevision,
		AttemptID: "fixture-1", Message: m.Message,
		Run: contracts.RunRef{WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID}}
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 15 * time.Second, ScheduleToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: 5 * time.Second, MaximumAttempts: 3},
	})
	var artifact contracts.Artifact
	err = workflow.ExecuteActivity(ctx, WriteEvidenceActivity, contracts.EvidenceWrite{
		EvidenceRoot: in.Enrollment.EvidenceRoot, Document: doc,
	}).Get(ctx, &artifact)
	return artifact, err
}

func matchesInstalledQueue(ctx workflow.Context, e contracts.Enrollment, id string) bool {
	return id == "" || (contracts.IsDigest(id) && workflow.GetInfo(ctx).TaskQueueName == e.PollQueue(id))
}
