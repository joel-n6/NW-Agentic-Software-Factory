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

func draftFeedback(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, targetPath string, reviews bool) (github.Feedback, error) {
	var target github.Target
	if err := jsoninput.Load(targetPath, &target); err != nil {
		return github.Feedback{}, err
	}
	return github.ObserveFeedback(ctx, e, handoff, target, reviews)
}
