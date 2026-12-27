package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
)

func deliveryPlanCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory delivery <pre-run|repair-preview|prepare-task|prepare-attempt> [options]")
		return nil, flag.ErrHelp
	}
	if args[0] == "prepare-task" {
		return prepareTaskCommand(ctx, args[1:], help)
	}
	if args[0] == "pre-run" {
		return preRunCommand(ctx, args[1:], help)
	}
	preview := args[0] == "repair-preview"
	if !preview && args[0] != "prepare-attempt" {
		return nil, contracts.Reject(contracts.CodeInvalid, "unknown delivery operation")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var enrollment, config, manifest, socket, runID, grantFile string
	var input launchpolicy.PreparedInputs
	flags.StringVar(&enrollment, "enrollment", "", "Exact enrolled delivery configuration JSON")
	flags.StringVar(&config, "delivery-config", "", "Reviewed private delivery configuration JSON")
	flags.StringVar(&manifest, "manifest", "", "Exact admitted task manifest JSON")
	flags.StringVar(&socket, "socket", "", "Absolute owner-only operator socket")
	flags.StringVar(&runID, "run-id", "", "Exact child run ID")
	var evidence string
	if preview {
		flags.StringVar(&evidence, "evidence-sha256", "", "Pending decision evidence digest from operator list")
	} else {
		flags.StringVar(&input.Config, "profile-template", "", "Reviewed synthetic native profile template JSON")
		flags.StringVar(&input.ContextRequest, "context-request", "", "Reviewed synthetic context selection JSON")
		flags.StringVar(&input.ProfileRoot, "profile-root", "", "Existing private directory for per-attempt native profiles")
		flags.StringVar(&input.SubjectBundle, "subject-bundle", "", "Reviewed synthetic runtime Git bundle")
		flags.StringVar(&grantFile, "grant", "", "Reviewed launch grant JSON; supply to install the plan")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || enrollment == "" || config == "" || manifest == "" || socket == "" || runID == "" ||
		preview && !contracts.IsDigest(evidence) || !preview && (input.Config == "" || input.ContextRequest == "" || input.ProfileRoot == "" || input.SubjectBundle == "") {
		if preview {
			return nil, contracts.Reject(contracts.CodeInvalid, "repair-preview requires enrollment, delivery config, manifest, socket, run ID and decision evidence digest")
		}
		return nil, contracts.Reject(contracts.CodeInvalid, "prepare-attempt requires the enrollment, delivery config, manifest, owner socket, exact run and reviewed profile inputs")
	}
	e, err := control.LoadEnrollment(enrollment)
	if err != nil {
		return nil, err
	}
	var cfg control.ClampDeliveryConfig
	if err := jsoninput.Load(config, &cfg); err != nil {
		return nil, err
	}
	m, err := control.LoadManifest(manifest)
	if err != nil {
		return nil, err
	}
	var grant *policy.Grant
	if grantFile != "" {
		grant = new(policy.Grant)
		if err := jsoninput.Load(grantFile, grant); err != nil {
			return nil, err
		}
	}
	a, err := operator.Call(ctx, socket, operator.Request{
		SchemaVersion: contracts.Version, Operation: operator.Status, RunID: runID, Manifest: m,
	})
	if err != nil {
		return nil, err
	}
	if preview {
		if a.Run.RunID != runID {
			return nil, contracts.Reject(contracts.CodeConflict, "owner returned a different run")
		}
		return control.InspectRepair(ctx, e, cfg, m, a, evidence, func(ctx context.Context, after string) (contracts.OperatorWorkPage, error) {
			return operator.List(ctx, socket, after)
		})
	}
	return control.PrepareDeliveryPlan(ctx, e, cfg, a, input, grant)
}

func prepareTaskCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("prepare-task", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	base := flags.String("enrollment", "", "Ordinary source enrollment JSON at the reviewed Git revision")
	instructions := flags.String("instructions", "", "Public UTF-8 instructions file (up to 4096 bytes)")
	check := flags.String("check", "", "Reviewed private Python CLI check JSON")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, "invalid prepare-task options")
	}
	if flags.NArg() != 0 || *base == "" || *instructions == "" || *check == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "prepare-task requires --enrollment, --instructions and --check")
	}
	enrollment, err := control.LoadEnrollment(*base)
	if err != nil {
		return nil, err
	}
	public, err := jsoninput.ReadUTF8(*instructions)
	if err != nil {
		return nil, err
	}
	var private contracts.PythonCLICheck
	if err := jsoninput.Load(*check, &private); err != nil {
		return nil, err
	}
	return candidate.PreparePublicFileTask(ctx, enrollment, string(public), private)
}
