package main

import (
	"context"
	"flag"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type stageOptions struct {
	by, approval, approvalDigest, receipt, receiptDigest string
}

func (s *stageOptions) flags(f *flag.FlagSet) {
	f.StringVar(&s.by, "staged-by", "", "Inspect an existing branch staged by operator or factory")
	f.StringVar(&s.approval, "push-approval", "", "Original push approval file")
	f.StringVar(&s.approvalDigest, "push-approval-sha256", "", "Reviewed digest of the push approval")
	f.StringVar(&s.receipt, "push-receipt", "", "Original branch-create output")
	f.StringVar(&s.receiptDigest, "push-receipt-sha256", "", "Reviewed digest of branch-create output")
}

func (s stageOptions) validate() error {
	if s.by == "factory" && s.approval != "" && s.receipt != "" && contracts.IsDigest(s.approvalDigest) && contracts.IsDigest(s.receiptDigest) {
		return nil
	}
	if (s.by == "" || s.by == "operator") && s.approval == "" && s.approvalDigest == "" && s.receipt == "" && s.receiptDigest == "" {
		return nil
	}
	return contracts.Reject(contracts.CodeInvalid, "only --staged-by factory takes and requires both pinned push files")
}

type branchStatus struct {
	SchemaVersion int                          `json:"schema_version"`
	Handoff       string                       `json:"handoff_evidence_sha256"`
	Intent        string                       `json:"intent_sha256"`
	StagedBy      string                       `json:"staged_by"`
	PushApproval  string                       `json:"push_approval_sha256,omitempty"`
	PushReceipt   string                       `json:"push_receipt_sha256,omitempty"`
	Token         string                       `json:"push_token"`
	Expiry        *time.Time                   `json:"push_token_expiry,omitempty"`
	Branch        github.BranchPushObservation `json:"branch"`
	Next          string                       `json:"next_action"`
}

func (s stageOptions) inspect(ctx context.Context, i *control.Installation, e contracts.Enrollment, r contracts.EnrollmentReceipt, a contracts.Admission, intent github.DraftIntent, app github.AppInstallationTarget, pin string) (branchStatus, error) {
	var empty branchStatus
	t := intent.Target
	report := branchStatus{SchemaVersion: contracts.Version, Handoff: a.Artifact.SHA256, Intent: pin, StagedBy: s.by, Token: "not_applicable", Next: "reconcile_branch"}
	if s.by == "factory" {
		var approval control.PublicationApproval
		if err := jsoninput.LoadPinned(s.approval, s.approvalDigest, &approval); err != nil {
			return empty, err
		}
		if err := approval.Validate(i.ID, e, r, a, intent); err != nil {
			return empty, err
		}
		if !approval.Authorizes("branch-create") || approval.IntentSHA256 != pin || approval.AppInstallation != app {
			return empty, contracts.Reject(contracts.CodeConflict, "push approval differs from the original intent or installation")
		}
		var receipt github.BranchCreation
		if err := jsoninput.LoadPinned(s.receipt, s.receiptDigest, &receipt); err != nil {
			return empty, err
		}
		token, err := receipt.PushTokenStatus(t, app, approval.ApprovedAt, time.Now().UTC())
		if err != nil {
			return empty, err
		}
		report.PushApproval, report.PushReceipt = s.approvalDigest, s.receiptDigest
		report.Token, report.Expiry = token, receipt.AppScope.ExpiresAt
	}
	check := func() error {
		return i.CheckStagedBranch(ctx, e, r.NamespaceID, t.RepositoryID, t.HeadBranch, s.approvalDigest)
	}
	if err := check(); err != nil {
		return empty, err
	}
	branch, err := github.InspectStagedBranch(ctx, e, intent, app)
	if err != nil {
		return empty, err
	}
	if err := check(); err != nil {
		return empty, err
	}
	report.Branch = branch
	if branch.State == "branch_observed" {
		report.Next = "review_fresh_draft_approval"
		if report.Token == "unconfirmed" {
			report.Next = "confirm_push_token_revocation_or_expiry"
		}
	}
	return report, nil
}
