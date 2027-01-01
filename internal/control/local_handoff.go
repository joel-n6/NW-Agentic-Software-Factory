package control

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
)

// Only ServeClampDelivery installs this guard, after binding the configuration
// and both workers. Activities never choose their settings or artifact roots.
type handoffWorker struct {
	controller           *Controller
	settings, candidates string
}

func (c *Controller) handoffWorker(cfg ClampDeliveryConfig) activities.ServiceHandoff {
	if c.installation == nil || cfg.ProviderSettingsRoot == "" || c.enrollment.Delivery == nil ||
		cfg.RepairGrant.LocalHandoff == (contracts.LocalHandoffOptIn{}) {
		return nil
	}
	return handoffWorker{controller: c, settings: cfg.ProviderSettingsRoot, candidates: cfg.CandidateRoot}
}

func (w handoffWorker) matchesActivity(info activity.Info, name string, run contracts.RunRef) bool {
	c := w.controller
	return c.installation != nil && info.Namespace == c.enrollment.Namespace && info.TaskQueue == c.taskQueue() &&
		info.WorkflowType != nil && info.WorkflowType.Name == workflows.DeliveryWorkflow &&
		info.ActivityType.Name == name && !info.IsLocalActivity &&
		info.WorkflowExecution.ID == run.WorkflowID && info.WorkflowExecution.RunID == run.RunID
}

// Derive the manifest from this activity's actual child, then follow the
// installed admission back to that child. OperatorStatus also verifies the
// parent history, installation, immutable child input and signed progress.
func (w handoffWorker) accepted(ctx context.Context, name string, call contracts.DeliveryCall) (contracts.FixtureInput, contracts.Admission, error) {
	var child contracts.FixtureInput
	var empty contracts.Admission
	if call.ServiceHandoff == nil || call.Validate() != nil || !activity.IsActivity(ctx) ||
		!w.matchesActivity(activity.GetInfo(ctx), name, call.Run) {
		return child, empty, contracts.Reject(contracts.CodeConflict, "handoff activity differs from its delivery child")
	}
	c := w.controller
	e := c.enrollment
	r, err := LoadReceipt(filepath.Join(e.EvidenceRoot, "enrollments", e.WorkflowID()+".json"))
	if err != nil || c.checkReceipt(r, false) != nil {
		return child, empty, unavailableOwnership()
	}
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	if err := c.firstInput(ctx, call.Run.WorkflowID, call.Run.RunID, workflows.DeliveryWorkflow, &child, parent); err != nil {
		return child, empty, err
	}
	a, err := c.OperatorStatus(ctx, r, child.Manifest, call.Run.RunID)
	if err != nil {
		return child, empty, err
	}
	if a.Run != call.Run || a.Delivery == nil || a.Delivery.CancellationRequested || a.Delivery.State != a.State ||
		!reflect.DeepEqual(a.Delivery.Call, call) || a.Artifact != nil {
		return child, empty, contracts.Reject(contracts.CodeConflict, "local handoff differs from the accepted update")
	}
	store := evidence.Store{Root: e.EvidenceRoot}
	if err := verifyRetainedClarifications(ctx, store, a, a.Delivery.Clarifications); err != nil {
		return child, empty, err
	}
	if repair := a.DraftRepair; repair != nil {
		if err := store.VerifyDraftRepair(ctx, a, *repair); err != nil {
			return child, empty, err
		}
		if err := c.restoreOriginalHandoff(ctx, r, child.Manifest, parent, *repair, w.candidates); err != nil {
			return child, empty, err
		}
	}
	return child, a, nil
}

// ClampDelivery only reads back the existing snapshot and verifier result
// here. The immutable completion is written separately by WriteHandoff.
func (w handoffWorker) CheckHandoff(ctx context.Context, step contracts.DeliveryStep) error {
	call := step.Call
	in, a, err := w.accepted(ctx, workflows.DeliveryActivity, call)
	if err != nil {
		return err
	}
	if a.State != "RUNNING" && !(a.State == "UNKNOWN" && step.Action == contracts.DeliveryObserve) ||
		step.Action != contracts.DeliveryStart && step.Action != contracts.DeliveryObserve {
		return contracts.Reject(contracts.CodeConflict, "service handoff is not active")
	}
	store := evidence.Store{Root: in.Enrollment.EvidenceRoot}
	if err := store.VerifyServiceHandoff(ctx, in, *call.ServiceHandoff); err != nil {
		return err
	}
	err = providerconfig.GuardLocalHandoff(ctx, w.settings, in.Enrollment, call, ctx.Err)
	if handoffPolicyDenied(err) {
		return contracts.Reject(contracts.CodeHandoffDenied, "service handoff no longer authorized")
	}
	return err
}

func (w handoffWorker) WriteHandoff(ctx context.Context, doc contracts.EvidenceDocument) (contracts.Artifact, error) {
	var empty contracts.Artifact
	if doc.Delivery == nil || doc.Validate() != nil {
		return empty, contracts.Reject(contracts.CodeInvalid, "invalid service handoff document")
	}
	call := doc.Delivery.Call
	in, a, err := w.accepted(ctx, workflows.WriteEvidenceActivity, call)
	if err != nil {
		return empty, err
	}
	if !matchesFinalHandoff(in, a, doc) {
		return empty, contracts.Reject(contracts.CodeConflict, "service evidence differs from the finalizing handoff")
	}
	store := evidence.Store{Root: in.Enrollment.EvidenceRoot}
	a.Delivery, a.State = doc.Delivery, doc.Delivery.State
	if err := store.VerifyFinalHandoff(ctx, in, a); err != nil {
		return empty, err
	}
	if err := verifyRestoredDeliveryBundle(ctx, in.Enrollment, w.candidates, *doc.Delivery, verifyOnly); err != nil {
		return empty, err
	}
	// A lost write reply permits readback of identical bytes even if policy
	// changed meanwhile. Never call Write on that path.
	if artifact, found, err := store.RecoverHandoff(ctx, doc); err != nil || found {
		return artifact, err
	}
	var artifact contracts.Artifact
	attempted := false
	err = providerconfig.GuardLocalHandoff(ctx, w.settings, in.Enrollment, call, func() error {
		attempted = true
		var writeErr error
		artifact, writeErr = store.Write(ctx, doc)
		return writeErr
	})
	if !attempted && handoffPolicyDenied(err) {
		// A timed-out writer might have committed after our first miss.
		// The policy check waited for that writer's settings lock.
		if existing, found, readErr := store.RecoverHandoff(ctx, doc); found || readErr != nil {
			return existing, readErr
		}
		return empty, contracts.Reject(contracts.CodeHandoffDenied, "service handoff denied before evidence publication")
	}
	return artifact, err
}

func handoffPolicyDenied(err error) bool {
	return errors.Is(err, providerconfig.ErrDenied) || errors.Is(err, providerconfig.ErrConflict)
}

func matchesFinalHandoff(in contracts.FixtureInput, a contracts.Admission, doc contracts.EvidenceDocument) bool {
	if a.State != "FINALIZING" || a.Delivery == nil || a.Delivery.State != a.State || a.Delivery.CancellationRequested {
		return false
	}
	final := *a.Delivery
	final.State = "SUCCEEDED"
	m := in.Manifest
	want := contracts.EvidenceDocument{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: in.RequestDigest, BaseRevision: m.BaseRevision,
		AttemptID: contracts.DeliveryAttemptID, Message: m.Message, Run: a.Run, Delivery: &final}
	return reflect.DeepEqual(doc, want)
}
