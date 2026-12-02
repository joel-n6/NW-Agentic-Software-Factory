package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
)

func deliveryPlanCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory delivery prepare-attempt [options]")
		return nil, flag.ErrHelp
	}
	if args[0] != "prepare-attempt" {
		return nil, contracts.Reject(contracts.CodeInvalid, "unknown delivery operation")
	}
	flags := flag.NewFlagSet("prepare-attempt", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var enrollment, config, manifest, socket, runID, grantFile string
	var input launchpolicy.PreparedInputs
	flags.StringVar(&enrollment, "enrollment", "", "Exact enrolled delivery configuration JSON")
	flags.StringVar(&config, "delivery-config", "", "Reviewed private delivery configuration JSON")
	flags.StringVar(&manifest, "manifest", "", "Exact admitted task manifest JSON")
	flags.StringVar(&socket, "socket", "", "Absolute owner-only operator socket")
	flags.StringVar(&runID, "run-id", "", "Exact child run ID")
	flags.StringVar(&input.Config, "profile-template", "", "Reviewed synthetic native profile template JSON")
	flags.StringVar(&input.ContextRequest, "context-request", "", "Reviewed synthetic context selection JSON")
	flags.StringVar(&input.ProfileRoot, "profile-root", "", "Existing private directory for per-attempt native profiles")
	flags.StringVar(&input.SubjectBundle, "subject-bundle", "", "Reviewed synthetic runtime Git bundle")
	flags.StringVar(&grantFile, "grant", "", "Reviewed launch grant JSON; supply to install the plan")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			flags.PrintDefaults()
			return nil, err
		}
		return nil, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || enrollment == "" || config == "" || manifest == "" || socket == "" || runID == "" ||
		input.Config == "" || input.ContextRequest == "" || input.ProfileRoot == "" || input.SubjectBundle == "" {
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
	return control.PrepareDeliveryPlan(ctx, e, cfg, a, input, grant)
}
