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

func draftCreateCommand(ctx context.Context, args []string, help io.Writer, jwt io.Reader, installed *control.Installation) (any, error) {
	flags := flag.NewFlagSet("draft-create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Path to the installed repository enrollment")
	receiptPath := flags.String("receipt", "", "Path to the exact active enrollment receipt")
	manifestPath := flags.String("manifest", "", "Path to the exact delivery task manifest")
	checkpointPath := flags.String("checkpoint", "", "Path to the saved successful delivery checkpoint")
	candidateRoot := flags.String("candidate-root", "", "Absolute path to the enrolled managed candidate store")
	intentPath := flags.String("intent", "", "Path to the reviewed draft intent")
	approvalPath := flags.String("approval", "", "Path to the installation owner's draft approval")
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
		return nil, contracts.Reject(contracts.CodeInvalid, "draft creation requires the installed factory launcher")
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
		return nil, contracts.Reject(contracts.CodeInvalid, "draft creation requires a delivery task")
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

	controller, err := control.OpenInstalled(ctx, enrollment, installed, false)
	if err != nil {
		return nil, err
	}
	defer controller.Close()
	if _, err := controller.CheckRestore(ctx, receipt, manifest, checkpoint, *candidateRoot); err != nil {
		return nil, err
	}

	target := intent.Target
	reserved, err := installed.DraftReserved(ctx, enrollment, receipt.NamespaceID, target.RepositoryID,
		target.BaseBranch, target.HeadBranch, *approvalSHA)
	if err != nil {
		return nil, err
	}
	if reserved {
		readback, err := github.ReconcileDraft(ctx, enrollment, intent, github.DraftIDs{})
		return github.DraftCreation{SchemaVersion: contracts.Version, State: "unconfirmed", Reason: "reservation_already_recorded",
			DispatchStatus: "reserved", Reconciliation: &readback}, err
	}
	if !approval.current(time.Now()) {
		return nil, contracts.Reject(contracts.CodeExpired, "draft approval is outside its dispatch window")
	}
	if !*stdin {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --app-jwt-stdin for an unreserved draft attempt")
	}
	ctx, cancel := context.WithDeadline(ctx, target.Deadline)
	defer cancel()
	jwt, err = draftJWTInput(ctx, jwt)
	if err != nil {
		return nil, err
	}
	return github.CreateDraft(ctx, enrollment, intent, approval.AppInstallation, jwt, func(ctx context.Context) error {
		return installed.ReserveDraft(ctx, enrollment, receipt.NamespaceID, target.RepositoryID, target.BaseBranch, target.HeadBranch, *approvalSHA)
	})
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
