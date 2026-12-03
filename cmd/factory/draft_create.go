package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const draftApprovalMaxAge = 5 * time.Minute

type draftApproval struct {
	SchemaVersion            int                          `json:"schema_version"`
	Effect                   string                       `json:"effect,omitempty"`
	InstallationID           string                       `json:"installation_id"`
	NamespaceID              string                       `json:"namespace_id"`
	EnrollmentRun            contracts.RunRef             `json:"enrollment_run"`
	Run                      contracts.RunRef             `json:"run"`
	HandoffEvidenceSHA256    string                       `json:"handoff_evidence_sha256"`
	IntentSHA256             string                       `json:"intent_sha256"`
	AppInstallation          github.AppInstallationTarget `json:"app_installation"`
	ApprovedAt               time.Time                    `json:"approved_at"`
	ExpiresAt                time.Time                    `json:"expires_at"`
	EffectiveActionsReviewed bool                         `json:"effective_actions_reviewed"`
	NoPublisherBypass        bool                         `json:"no_publisher_bypass"`
	ExclusiveRefCustody      bool                         `json:"exclusive_ref_custody"`
}

func createPublicationCommand(ctx context.Context, command string, args []string, help io.Writer, jwt io.Reader, installed *control.Installation) (any, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Path to the installed repository enrollment")
	receiptPath := flags.String("receipt", "", "Path to the exact active enrollment receipt")
	manifestPath := flags.String("manifest", "", "Path to the exact delivery task manifest")
	checkpointPath := flags.String("checkpoint", "", "Path to the saved successful delivery checkpoint")
	candidateRoot := flags.String("candidate-root", "", "Absolute path to the enrolled managed candidate store")
	intentPath := flags.String("intent", "", "Path to the reviewed draft intent")
	approvalPath := flags.String("approval", "", "Path to the installation owner's approval for this operation")
	approvalSHA := flags.String("approval-sha256", "", "SHA-256 of the independently reviewed approval bytes")
	stdin := flags.Bool("app-jwt-stdin", false, "Read a signed App JWT on standard input for an unreserved attempt")
	err := flags.Parse(args)
	if err == flag.ErrHelp {
		flags.SetOutput(help)
		flags.PrintDefaults()
		return nil, err
	}
	if err != nil || flags.NArg() != 0 || *enrollmentPath == "" || *receiptPath == "" || *manifestPath == "" ||
		*checkpointPath == "" || *candidateRoot == "" || *intentPath == "" || *approvalPath == "" || !contracts.IsDigest(*approvalSHA) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --enrollment, --receipt, --manifest, --checkpoint, --candidate-root, --intent, --approval and --approval-sha256")
	}
	if installed == nil {
		return nil, contracts.Reject(contracts.CodeInvalid, "publication requires the installed factory launcher")
	}

	var approval draftApproval
	if err := jsoninput.LoadPinned(*approvalPath, *approvalSHA, &approval); err != nil {
		return nil, err
	}
	var intent github.DraftIntent
	if err := jsoninput.LoadPinned(*intentPath, approval.IntentSHA256, &intent); err != nil {
		return nil, err
	}
	enrollment, err := control.LoadEnrollment(*enrollmentPath)
	if err != nil {
		return nil, err
	}
	receipt, err := control.LoadReceipt(*receiptPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, contracts.Reject(contracts.CodeMissingLineage, "enrollment receipt is missing")
	}
	if err != nil {
		return nil, err
	}
	manifest, err := control.LoadManifest(*manifestPath)
	if err != nil {
		return nil, err
	}
	if !manifest.DeliverCandidate {
		return nil, contracts.Reject(contracts.CodeInvalid, "publication requires a delivery task")
	}
	if err := control.ValidateRestoreRoute(enrollment, manifest, *candidateRoot); err != nil {
		return nil, err
	}
	var checkpoint contracts.Admission
	if err := jsoninput.Load(*checkpointPath, &checkpoint); err != nil {
		return nil, err
	}
	if err := approval.validate(installed.ID, enrollment, receipt, checkpoint, intent); err != nil {
		return nil, err
	}
	if !approval.authorizes(command) {
		return nil, contracts.Reject(contracts.CodeConflict, "the reviewed approval does not authorize this publication operation")
	}

	controller, err := control.OpenInstalled(ctx, enrollment, installed, false)
	if err != nil {
		return nil, err
	}
	defer controller.Close()
	op := publicationAttempt{installed: installed, enrollment: enrollment, namespaceID: receipt.NamespaceID,
		approval: approval, approvalSHA: *approvalSHA, intent: intent, jwt: jwt, signerEnabled: *stdin}
	if command == "branch-create" {
		var result any
		err := controller.WithReviewedHandoff(ctx, receipt, manifest, checkpoint, *candidateRoot, func(ctx context.Context, dir, format string) error {
			var effectErr error
			result, effectErr = op.publish(ctx, dir, format)
			return effectErr
		})
		return result, err
	}
	if _, err := controller.CheckRestore(ctx, receipt, manifest, checkpoint, *candidateRoot); err != nil {
		return nil, err
	}
	return op.publish(ctx, "", "")
}

type publicationAttempt struct {
	installed     *control.Installation
	enrollment    contracts.Enrollment
	namespaceID   string
	approval      draftApproval
	approvalSHA   string
	intent        github.DraftIntent
	jwt           io.Reader
	signerEnabled bool
}

func (p publicationAttempt) publish(ctx context.Context, objectDirectory, objectFormat string) (any, error) {
	push := p.approval.Effect == "push"
	checked, consume := p.installed.DraftReserved, p.installed.ReserveDraft
	if push {
		checked, consume = p.installed.BranchReserved, p.installed.ReserveBranch
	}
	target := p.intent.Target
	reserved, err := checked(ctx, p.enrollment, p.namespaceID, target.RepositoryID,
		target.BaseBranch, target.HeadBranch, p.approvalSHA)
	if err != nil {
		return nil, err
	}
	if reserved {
		if push {
			readback, err := github.ObserveBranchPush(ctx, p.enrollment, target, p.approval.AppInstallation)
			return github.BranchCreation{SchemaVersion: contracts.Version, State: "unconfirmed", Reason: "reservation_already_recorded",
				DispatchStatus: "reserved", Observation: &readback}, err
		}
		readback, err := github.ReconcileDraft(ctx, p.enrollment, p.intent, github.DraftIDs{})
		return github.DraftCreation{SchemaVersion: contracts.Version, State: "unconfirmed", Reason: "reservation_already_recorded",
			DispatchStatus: "reserved", Reconciliation: &readback}, err
	}
	if !p.approval.current(time.Now()) {
		return nil, contracts.Reject(contracts.CodeExpired, "publication approval is outside its dispatch window")
	}
	if !p.signerEnabled {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --app-jwt-stdin for an unreserved publication attempt")
	}
	ctx, cancel := context.WithDeadline(ctx, target.Deadline)
	defer cancel()
	jwt, err := draftJWTInput(ctx, p.jwt)
	if err != nil {
		return nil, err
	}
	reserve := func(ctx context.Context) error {
		return consume(ctx, p.enrollment, p.namespaceID, target.RepositoryID, target.BaseBranch, target.HeadBranch, p.approvalSHA)
	}
	if push {
		return github.CreateBranch(ctx, p.enrollment, p.intent, p.approval.AppInstallation, objectDirectory, objectFormat, jwt, reserve)
	}
	return github.CreateDraft(ctx, p.enrollment, p.intent, p.approval.AppInstallation, jwt, reserve)
}

func (a draftApproval) authorizes(command string) bool {
	// Approvals issued before branch publication existed authorize a draft only.
	return command == "draft-create" && (a.Effect == "" || a.Effect == "draft") ||
		command == "branch-create" && a.Effect == "push"
}

func (a draftApproval) validate(installationID string, e contracts.Enrollment, receipt contracts.EnrollmentReceipt,
	handoff contracts.Admission, intent github.DraftIntent) error {
	app := a.AppInstallation
	if a.SchemaVersion != contracts.Version || !a.EffectiveActionsReviewed || !a.NoPublisherBypass || !a.ExclusiveRefCustody ||
		!contracts.IsDigest(a.InstallationID) || !contracts.IsDigest(a.HandoffEvidenceSHA256) || !contracts.IsDigest(a.IntentSHA256) ||
		a.NamespaceID == "" || app.SchemaVersion != contracts.Version || app.AppID == 0 || app.InstallationID == 0 || app.AccountID == 0 ||
		a.ApprovedAt.IsZero() || a.ApprovedAt.Location() != time.UTC || a.ExpiresAt.Location() != time.UTC ||
		!a.ExpiresAt.After(a.ApprovedAt) || a.ExpiresAt.Sub(a.ApprovedAt) > draftApprovalMaxAge {
		return contracts.Reject(contracts.CodeInvalid, "draft requires a short owner approval confirming effective Actions policy, no bypass and custody of both refs")
	}
	if intent.Target.Deadline.After(a.ExpiresAt) || !intent.Target.Deadline.After(a.ApprovedAt) {
		return contracts.Reject(contracts.CodeConflict, "draft target deadline differs from the approved dispatch window")
	}
	if err := github.ValidateHandoffTarget(e, handoff, intent.Target); err != nil {
		return err
	}
	if a.InstallationID != installationID || a.InstallationID != receipt.InstallationID || a.NamespaceID != receipt.NamespaceID ||
		a.EnrollmentRun != (contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}) ||
		a.Run != handoff.Run || a.HandoffEvidenceSHA256 != handoff.Artifact.SHA256 {
		return contracts.Reject(contracts.CodeConflict, "draft approval differs from the installed enrollment or verified handoff")
	}
	return nil
}

func (a draftApproval) current(now time.Time) bool {
	return !now.Before(a.ApprovedAt) && now.Before(a.ExpiresAt)
}
