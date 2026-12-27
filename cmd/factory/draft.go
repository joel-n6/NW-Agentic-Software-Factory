package main

import (
	"context"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func draftCommand(ctx context.Context, command string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Independent local repository enrollment JSON")
	var inputPath, intentSHA256, workflowPath, approvalPath, approvalSHA256 string
	var retained github.DraftIDs
	required := "supply --enrollment and --target"
	if command == "branch-reconcile" {
		required = "supply --enrollment, --intent, --approval and --approval-sha256"
		flags.StringVar(&inputPath, "intent", "", "Original branch publication intent JSON")
		flags.StringVar(&approvalPath, "approval", "", "Original branch publication approval JSON")
		flags.StringVar(&approvalSHA256, "approval-sha256", "", "Reviewed SHA-256 of the original approval file")
	} else if command == "draft-reconcile" {
		required = "supply --enrollment, --intent and --intent-sha256"
		flags.StringVar(&inputPath, "intent", "", "Previously reviewed immutable draft intent JSON")
		flags.StringVar(&intentSHA256, "intent-sha256", "", "SHA-256 of the reviewed intent file")
		flags.Uint64Var(&retained.Number, "draft-number", 0, "Optional retained GitHub pull request number")
		flags.Uint64Var(&retained.ID, "draft-id", 0, "Optional retained GitHub pull request ID")
	} else {
		flags.StringVar(&inputPath, "target", "", "Operator-reviewed draft target and check identity JSON")
	}
	if command == "draft-workflow" {
		flags.StringVar(&workflowPath, "workflow-run", "", "Reviewed workflow, event, run attempt and expected runner label JSON")
		required = "supply --enrollment, --target and --workflow-run"
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		if command == "branch-reconcile" {
			return nil, contracts.Reject(contracts.CodeInvalid, required)
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || *enrollmentPath == "" || inputPath == "" || (command == "draft-workflow" && workflowPath == "") ||
		command == "branch-reconcile" && (approvalPath == "" || !contracts.IsDigest(approvalSHA256)) {
		return nil, contracts.Reject(contracts.CodeInvalid, required)
	}
	e, err := control.LoadEnrollment(*enrollmentPath)
	if err != nil {
		return nil, err
	}
	if command == "branch-reconcile" {
		var approval control.PublicationApproval
		if err := jsoninput.LoadPinned(approvalPath, approvalSHA256, &approval); err != nil {
			return nil, err
		}
		if approval.SchemaVersion != contracts.Version || !approval.Authorizes("branch-create") {
			return nil, contracts.Reject(contracts.CodeConflict, "branch readback requires the original push approval")
		}
		var intent github.DraftIntent
		if err := jsoninput.LoadPinned(inputPath, approval.IntentSHA256, &intent); err != nil {
			return nil, err
		}
		return github.ObserveBranchPush(ctx, e, intent.Target, approval.AppInstallation)
	}
	if command == "draft-reconcile" {
		var intent github.DraftIntent
		if err := jsoninput.LoadPinned(inputPath, intentSHA256, &intent); err != nil {
			return nil, err
		}
		return github.ReconcileDraft(ctx, e, intent, retained)
	}
	var target github.Target
	if err := jsoninput.Load(inputPath, &target); err != nil {
		return nil, err
	}
	if command == "draft-preflight" {
		return github.Preflight(ctx, e, target)
	}
	if command == "draft-workflow" {
		var pin github.WorkflowRunTarget
		if err := jsoninput.Load(workflowPath, &pin); err != nil {
			return nil, err
		}
		return github.ObserveWorkflow(ctx, e, target, pin)
	}
	return github.Observe(ctx, e, target)
}

type draftFeedbackOptions struct {
	intent, digest             string
	workflows, workflowsDigest string
	reads                      *reviewReads
	reviews                    bool
}

// A missing draft response does not imply the write failed. Keep the original
// intent separate from the IDs and check deadline of a later observation.
type recoveredFeedback struct {
	WorkflowPairSHA256    string                      `json:"workflow_pair_sha256,omitempty"`
	Workflows             *github.DraftWorkflowReport `json:"workflows,omitempty"`
	Correction            correctionStatus            `json:"correction"`
	SchemaVersion         int                         `json:"schema_version"`
	Run                   contracts.RunRef            `json:"run"`
	HandoffEvidenceSHA256 string                      `json:"handoff_evidence_sha256"`
	IntentSHA256          string                      `json:"intent_sha256"`
	Reconciliation        github.DraftReconciliation  `json:"reconciliation"`
	Feedback              *github.Feedback            `json:"feedback,omitempty"`
	NextAction            string                      `json:"next_action"`
}

func (o draftFeedbackOptions) read(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, installed bool, targetPath string) (any, error) {
	var target github.Target
	var ids github.DraftIDs
	var pair github.DraftWorkflowPair
	if o.workflows != "" || o.workflowsDigest != "" {
		if targetPath == "" || o.intent == "" || o.workflows == "" || !contracts.IsDigest(o.workflowsDigest) {
			return nil, contracts.Reject(contracts.CodeInvalid, "workflow pair requires both file pins, the original intent and an existing draft target")
		}
		if err := jsoninput.LoadPinned(o.workflows, o.workflowsDigest, &pair); err != nil {
			return nil, err
		}
		o.reviews = true
	}
	if targetPath != "" {
		if err := jsoninput.Load(targetPath, &target); err != nil {
			return nil, err
		}
		if err := github.ValidateHandoffTarget(e, handoff, target); err != nil {
			return nil, err
		}
		discover := o.intent != "" && o.workflows == "" && target.DraftNumber == 0 && target.DraftID == 0
		if !discover && (target.DraftNumber == 0 || target.DraftID == 0) {
			return nil, contracts.Reject(contracts.CodeInvalid, "observation requires the exact existing draft number and ID")
		}
		ids = github.DraftIDs{Number: target.DraftNumber, ID: target.DraftID}
	}
	var intent github.DraftIntent
	if o.intent != "" {
		if err := jsoninput.LoadPinned(o.intent, o.digest, &intent); err != nil {
			return nil, err
		}
		if err := control.ValidatePublicationHandoff(e, handoff, intent); err != nil {
			return nil, err
		}
		if targetPath == "" {
			target = intent.Target
		} else {
			stable := target
			stable.DraftNumber, stable.DraftID, stable.Deadline = 0, 0, intent.Target.Deadline
			if stable != intent.Target {
				return nil, contracts.Reject(contracts.CodeConflict, "draft target differs from the original publication intent")
			}
		}
	}
	ctx, cleanup, err := o.reads.open(ctx, contracts.PublicGitHubRepository{Owner: target.Owner, Name: target.Repository, ID: target.RepositoryID})
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if o.intent == "" {
		return github.ObserveFeedback(ctx, e, handoff, target, o.reviews)
	}
	observed, err := github.ReconcileDraft(ctx, e, intent, ids)
	if err != nil {
		return nil, err
	}
	report := recoveredFeedback{
		SchemaVersion: contracts.Version, Run: handoff.Run,
		HandoffEvidenceSHA256: handoff.Artifact.SHA256, IntentSHA256: o.digest,
		Correction:     describeCorrection(e, handoff, installed, nil),
		Reconciliation: observed, NextAction: "reconcile_original_intent",
	}
	if observed.State != "draft_observed" || observed.ObservedDraft == nil {
		return report, nil
	}
	if targetPath == "" {
		// Dispatch authority and the operator's CI observation window are independent.
		report.NextAction = "supply_observation_target"
		return report, nil
	}
	target.DraftNumber, target.DraftID = observed.ObservedDraft.Number, observed.ObservedDraft.ID
	if o.workflows != "" {
		workflows, err := github.ObserveDraftWorkflows(ctx, e, target, pair)
		if err != nil {
			return nil, err
		}
		report.Workflows, report.WorkflowPairSHA256 = &workflows, o.workflowsDigest
	}
	// Read the current draft again after both earlier workflow observations.
	var feedback github.Feedback
	if report.Workflows != nil {
		feedback, err = github.ObserveWorkflowFeedback(ctx, e, handoff, target, *report.Workflows)
	} else {
		feedback, err = github.ObserveFeedback(ctx, e, handoff, target, o.reviews)
	}
	if err != nil {
		return nil, err
	}
	report.Feedback, report.NextAction = &feedback, feedback.NextAction
	report.Correction = describeCorrection(e, handoff, installed, &feedback)
	if report.Workflows != nil {
		report.NextAction = workflowGuidance(*report.Workflows, feedback)
	}
	return report, nil
}

// A historical handoff can rule out a correction. It cannot prove a slot
// remains free: another child may already have claimed it.
type correctionStatus struct {
	Attempt           int               `json:"build_attempt"`
	Limit             string            `json:"limit_status"`
	Signal            string            `json:"feedback_status"`
	OriginalRun       *contracts.RunRef `json:"original_run,omitempty"`
	OriginalCandidate string            `json:"original_candidate,omitempty"`
	OriginalHandoff   string            `json:"original_handoff_sha256,omitempty"`
}

// Called only after CheckRestore and ValidatePublicationHandoff.
func describeCorrection(e contracts.Enrollment, a contracts.Admission, installed bool, f *github.Feedback) correctionStatus {
	call := a.Delivery.Call
	out := correctionStatus{Attempt: call.Attempt, Limit: "unconfirmed", Signal: "draft_unconfirmed"}
	switch {
	case a.DraftRepair != nil:
		out.Limit = "correction_consumed"
		out.OriginalRun = &a.DraftRepair.OriginalRun
		out.OriginalCandidate = a.DraftRepair.OriginalReview.CandidateRevision
		out.OriginalHandoff = a.DraftRepair.HandoffEvidenceSHA256
	case call.Attempt == 2:
		out.Limit = "second_build_consumed"
	case e.Delivery != nil && e.Delivery.FundedPublicTask:
		out.Limit = "single_dispatch"
	case !installed || e.Delivery == nil || e.Delivery.TaskSHA256 == "":
		out.Limit = "outside_installed_public_task"
	case call.Attempt == 1 && call.TaskSHA256 == e.Delivery.TaskSHA256 && contracts.IsDigest(call.TaskSHA256):
		out.Limit = "verify_remaining_slot_with_controller"
	}
	if f == nil || f.Run != a.Run || f.HandoffEvidenceSHA256 != a.Artifact.SHA256 ||
		f.Observation.Target.HeadSHA != call.Candidate || f.Observation.Target.BaseSHA != call.BaseRevision {
		return out
	}
	switch f.State {
	case "check_succeeded", "check_failed", "pending", "check_missing", "protection_wait",
		"check_setup_failure", "stale_check", "check_cancelled", "timed_out", "action_required", "inconclusive":
	default:
		return out
	}
	out.Signal = "no_confirmed_correction_signal"
	if reviews := f.Observation.Reviews; reviews != nil {
		switch reviews.State {
		case "conflicting_reviews":
			out.Signal = "resolve_conflicting_reviews"
			return out
		case "changes_requested":
			for _, r := range reviews.Exact {
				if r.State == "CHANGES_REQUESTED" && r.ID != 0 && r.CommitSHA == call.Candidate && contracts.IsDigest(r.BodySHA256) {
					out.Signal = "inspect_exact_change_request"
					return out
				}
			}
		}
	}
	if check := f.Observation.Check; f.State == "check_failed" && check != nil && check.HeadSHA == call.Candidate && check.Conclusion == "failure" {
		out.Signal = "verify_dedicated_code_check_and_annotation"
	}
	return out
}

// Keep an earlier successful run distinct from current check and review evidence.
func workflowGuidance(w github.DraftWorkflowReport, f github.Feedback) string {
	switch f.State {
	case "stale_candidate", "blocked", "unconfirmed_check_identity", "inconclusive":
		return f.NextAction
	}
	for _, state := range []string{"blocked", "failed", "action_required", "timed_out", "inconclusive", "unconfirmed", "pending"} {
		if w.Push.State == state || w.Pull.State == state {
			if state == "pending" {
				// The draft was reread after the workflow pair. Only wait if
				// that newer observation has no action requiring attention.
				awaitingFirstCheck := w.Pull.State == "pending" && w.Pull.Check == nil &&
					f.State == "check_missing" && f.Observation.Reason == "expected_check_not_observed_on_head"
				if awaitingFirstCheck || f.State == "pending" ||
					(f.State == "check_succeeded" && f.NextAction == "inspect_current_review") {
					if reviews := f.Observation.Reviews; reviews != nil {
						switch reviews.State {
						case "changes_requested":
							return "inspect_review_changes"
						case "conflicting_reviews":
							return "inspect_conflicting_reviews"
						case "unconfirmed":
							return "inspect_current_review"
						}
					}
					return "wait_for_workflow"
				}
				return f.NextAction
			}
			return "inspect_workflow_" + state
		}
	}
	if w.Push.State != "success" || w.Pull.State != "success" {
		return "inspect_workflow_unconfirmed"
	}
	if f.State != "check_succeeded" || f.NextAction != "inspect_current_review" {
		return f.NextAction
	}
	if w.Push.Check == nil || w.Pull.Check == nil || w.Push.Check.ID == w.Pull.Check.ID ||
		f.Observation.Check == nil || f.Observation.Check.ID != w.Pull.Check.ID ||
		f.Observation.Check.HeadSHA != w.Pull.Check.HeadSHA {
		return "reconcile_tested_revision"
	}
	if w.Base == nil || w.Base.Unavailable != "" || w.Base.PullRequestRule == nil || !*w.Base.PullRequestRule ||
		w.Base.PinnedCheckRequired == nil || !*w.Base.PinnedCheckRequired || w.Base.MaxRequiredApprovalCount == nil || *w.Base.MaxRequiredApprovalCount < 1 {
		return "inspect_branch_requirements"
	}
	if f.Observation.Reviews == nil || f.Observation.Reviews.State == "unconfirmed" {
		return "inspect_current_review"
	}
	return "inspect_required_human_approval"
}
