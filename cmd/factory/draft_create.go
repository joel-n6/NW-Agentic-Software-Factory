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

func createPublicationCommand(ctx context.Context, command string, args []string, help io.Writer, jwt io.Reader, installed *control.Installation) (any, error) {
	preview := command == "branch-preflight"
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Path to the installed repository enrollment")
	receiptPath := flags.String("receipt", "", "Path to the exact active enrollment receipt")
	manifestPath := flags.String("manifest", "", "Path to the exact delivery task manifest")
	checkpointPath := flags.String("checkpoint", "", "Path to the saved successful delivery checkpoint")
	candidateRoot := flags.String("candidate-root", "", "Absolute path to the enrolled managed candidate store")
	intentPath := flags.String("intent", "", "Path to the reviewed draft intent")
	var approvalPath, approvalSHA, intentSHA, appPath string
	var signerEnabled bool
	var staged stageOptions
	var reads *reviewReads
	if preview {
		reads = reviewReadFlags(flags)
		staged.flags(flags)
		flags.StringVar(&intentSHA, "intent-sha256", "", "Exact reviewed SHA-256 of the proposed intent")
		flags.StringVar(&appPath, "installation", "", "Path to the reviewed GitHub App installation pins")
	} else {
		flags.StringVar(&approvalPath, "approval", "", "Path to the installation owner's approval for this operation")
		flags.StringVar(&approvalSHA, "approval-sha256", "", "SHA-256 of the independently reviewed approval bytes")
		flags.BoolVar(&signerEnabled, "app-jwt-stdin", false, "Read a signed App JWT on standard input for an unreserved attempt")
	}
	err := flags.Parse(args)
	if err == flag.ErrHelp {
		flags.SetOutput(help)
		flags.PrintDefaults()
		return nil, err
	}
	if err != nil || flags.NArg() != 0 || *enrollmentPath == "" || *receiptPath == "" || *manifestPath == "" ||
		*checkpointPath == "" || *candidateRoot == "" || *intentPath == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --enrollment, --receipt, --manifest, --checkpoint, --candidate-root and --intent")
	}
	if installed == nil {
		return nil, contracts.Reject(contracts.CodeInvalid, "publication requires the installed factory launcher")
	}

	var approval control.PublicationApproval
	var app github.AppInstallationTarget
	if preview {
		if err := staged.validate(); err != nil {
			return nil, err
		}
		if appPath == "" || !contracts.IsDigest(intentSHA) {
			return nil, contracts.Reject(contracts.CodeInvalid, "branch preflight requires --intent-sha256 and --installation")
		}
		if err := jsoninput.Load(appPath, &app); err != nil {
			return nil, err
		}
	} else {
		if approvalPath == "" || !contracts.IsDigest(approvalSHA) {
			return nil, contracts.Reject(contracts.CodeInvalid, "publication requires --approval and --approval-sha256")
		}
		if err := jsoninput.LoadPinned(approvalPath, approvalSHA, &approval); err != nil {
			return nil, err
		}
		intentSHA, app = approval.IntentSHA256, approval.AppInstallation
	}
	var intent github.DraftIntent
	if err := jsoninput.LoadPinned(*intentPath, intentSHA, &intent); err != nil {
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
	if preview {
		if err := control.ValidatePublicationHandoff(enrollment, checkpoint, intent); err != nil {
			return nil, err
		}
	} else {
		if err := approval.Validate(installed.ID, enrollment, receipt, checkpoint, intent); err != nil {
			return nil, err
		}
		if !approval.Authorizes(command) {
			return nil, contracts.Reject(contracts.CodeConflict, "the reviewed approval does not authorize this publication operation")
		}
	}

	controller, err := control.OpenInstalled(ctx, enrollment, installed, false)
	if err != nil {
		return nil, err
	}
	defer controller.Close()
	op := publicationAttempt{installed: installed, enrollment: enrollment, namespaceID: receipt.NamespaceID,
		approval: approval, approvalSHA: approvalSHA, intent: intent, jwt: jwt, signerEnabled: signerEnabled}
	if preview || command == "branch-create" {
		var result any
		err := controller.WithReviewedHandoff(ctx, receipt, manifest, checkpoint, *candidateRoot, func(ctx context.Context, dir, format string) error {
			if preview {
				t := intent.Target
				ctx, cleanup, err := reads.open(ctx, contracts.PublicGitHubRepository{Owner: t.Owner, Name: t.Repository, ID: t.RepositoryID})
				if err != nil {
					return err
				}
				defer cleanup()
				if staged.by != "" {
					result, err = staged.inspect(ctx, installed, enrollment, receipt, checkpoint, intent, app, intentSHA)
					return err
				}
				observation, err := github.ObserveBranchPreflight(ctx, enrollment, intent, app, format)
				if err != nil {
					return err
				}
				result = struct {
					github.BranchPreflightReport
					IntentSHA256  string `json:"intent_sha256"`
					HandoffSHA256 string `json:"handoff_evidence_sha256"`
				}{BranchPreflightReport: observation, IntentSHA256: intentSHA, HandoffSHA256: checkpoint.Artifact.SHA256}
				return nil
			}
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
	approval      control.PublicationApproval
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
	if !p.approval.Current(time.Now()) {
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
