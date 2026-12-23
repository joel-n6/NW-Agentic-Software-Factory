package main

import (
	"context"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func providerCommand(ctx context.Context, args []string, output io.Writer) (any, error) {
	if len(args) == 0 {
		return nil, contracts.Reject(contracts.CodeInvalid, "use factory settings <show|history|validate|check|plan|involvement|save> [options]")
	}
	action := args[0]
	flags := flag.NewFlagSet("settings "+action, flag.ContinueOnError)
	flags.SetOutput(output)
	var directory, input, expected, id, approvalPath string
	switch action {
	case "show", "history":
		flags.StringVar(&directory, "settings", "", "Absolute owner-only settings directory")
	case "validate":
		flags.StringVar(&input, "input", "", "Factory settings JSON without secret values")
	case "check":
		flags.StringVar(&directory, "settings", "", "Absolute owner-only settings directory")
		flags.StringVar(&expected, "revision", "", "Exact saved settings revision")
		flags.StringVar(&id, "connection", "", "Saved connection ID")
	case "involvement", "plan", "save":
		flags.StringVar(&directory, "settings", "", "Absolute owner-only settings directory")
		flags.StringVar(&input, "input", "", "Reviewed factory settings JSON")
		flags.StringVar(&expected, "revision", "", "Expected settings revision. Omit for a new store.")
		if action == "save" {
			flags.StringVar(&approvalPath, "policy-approvals", "", "JSON array of signatures from previous policy editors")
		}
	default:
		return nil, contracts.Reject(contracts.CodeInvalid, "use factory settings <show|history|validate|check|plan|involvement|save> [options]")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, contracts.Reject(contracts.CodeInvalid, "unexpected factory settings argument")
	}
	if action == "history" {
		return providerconfig.History(directory)
	}
	if action == "show" {
		return providerconfig.Load(directory)
	}
	if action == "check" {
		return providerconfig.Check(ctx, directory, expected, id)
	}
	var config providerconfig.Config
	if err := jsoninput.Load(input, &config); err != nil {
		return nil, providerconfig.ErrInvalid
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if action == "save" {
		var approvals []providerconfig.PolicyApproval
		if approvalPath != "" {
			if err := jsoninput.Load(approvalPath, &approvals); err != nil {
				return nil, err
			}
		}
		return providerconfig.SaveWithPolicyApprovals(ctx, directory, expected, config, approvals)
	}
	if action == "plan" || action == "involvement" {
		snapshot, err := providerconfig.Load(directory)
		if err != nil {
			return nil, err
		}
		if snapshot.Revision != expected {
			return nil, providerconfig.ErrConflict
		}
		if action == "involvement" {
			return providerconfig.PreviewInvolvement(snapshot, config)
		}
		return providerconfig.PreviewPolicyChanges(snapshot, config)
	}
	return config, nil
}
