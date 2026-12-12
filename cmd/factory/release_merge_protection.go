package main

import (
	"context"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseMergeProtection(ctx context.Context, args []string, help io.Writer) (github.MergeProtectionObservation, error) {
	var out github.MergeProtectionObservation
	flags := flag.NewFlagSet("release merge-protection-status", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	var owner github.MergeOwnerReadback
	flags.BoolVar(&owner.VerifyBypass, "verify-bypass", false, "Inspect active ruleset bypass lists through the signed-in GitHub CLI")
	flags.StringVar(&owner.Reviewer, "reviewer", "", "Check the named GitHub reviewer account through the signed-in GitHub CLI")
	flags.StringVar(&owner.Contributor, "contributor", "", "Prospective contributor account to compare with the reviewer")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the saved settings revision and exact repository scope")
	}
	return providerconfig.ObserveMergeProtection(ctx, *settings, *scope, *revision, owner)
}
