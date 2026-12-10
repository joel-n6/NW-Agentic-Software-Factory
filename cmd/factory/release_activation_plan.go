package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type activationPlan struct {
	SchemaVersion int                             `json:"schema_version"`
	Scope         contracts.Scope                 `json:"scope"`
	Settings      string                          `json:"settings_revision"`
	Current       control.ReleaseGeneration       `json:"current_generation"`
	Build         github.VerifiedCandidateArchive `json:"verified_build"`
	Executables   github.CandidateExecutables     `json:"executables"`
}

func releaseActivationPlan(ctx context.Context, args []string, help io.Writer) (activationPlan, error) {
	var out activationPlan
	flags := flag.NewFlagSet("release plan-activation", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Exact settings revision")
	root := flags.String("root", "", "Absolute installation directory")
	expected := flags.String("expect-generation", "", "Exact current installation generation SHA-256")
	merge := flags.String("merge", "", "Exact independently reviewed merge revision")
	run := flags.Uint64("run-id", 0, "Exact Actions run ID")
	attempt := flags.Uint64("attempt", 0, "Exact Actions attempt number")
	directory := flags.String("download-dir", "", "Absolute directory containing the verified artifact files")
	scope := releaseScopeFlags(flags)
	verifier := selectedArchiveFlags(flags)
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*settings) || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		!filepath.IsAbs(*root) || !filepath.IsAbs(*directory) || !contracts.IsDigest(*expected) ||
		*merge == "" || *run == 0 || *attempt == 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "activation plan requires the saved scope, installation generation, merge and exact build attempt")
	}
	current, err := control.ReadRelease(ctx, *root)
	if err != nil {
		return out, err
	}
	if current.GenerationSHA256 != *expected {
		return out, contracts.Reject(contracts.CodeConflict, "installation generation changed before planning")
	}
	selection, err := providerconfig.ReadCurrentCandidateSelection(*settings, *scope, *revision, time.Now())
	if err != nil {
		return out, err
	}
	if selection == nil || selection.Selection.Proposal.Revision != *merge {
		return out, contracts.Reject(contracts.CodeConflict, "the signed selection does not match the reviewed merge")
	}
	build, err := verifySelectedArchive(ctx, *settings, *scope, *revision, *run, *attempt, *directory, verifier)
	if err != nil {
		return out, err
	}
	proposal := selection.Selection.Proposal
	if build.Revision != *merge || !build.Repository.Same(proposal.Repository) {
		return out, contracts.Reject(contracts.CodeConflict, "the attested build does not match the reviewed repository and merge")
	}
	pair, err := github.CandidateArchiveExecutables(ctx, build, *directory)
	if err != nil {
		return out, err
	}
	latest, err := control.ReadRelease(ctx, *root)
	if err != nil {
		return out, err
	}
	if latest != current {
		return out, contracts.Reject(contracts.CodeConflict, "installation generation changed during planning")
	}
	latestSelection, err := providerconfig.ReadCurrentCandidateSelection(*settings, *scope, *revision, time.Now())
	if err != nil {
		return out, err
	}
	if latestSelection == nil || *latestSelection != *selection {
		return out, contracts.Reject(contracts.CodeConflict, "the signed selection changed during planning")
	}
	return activationPlan{SchemaVersion: contracts.Version, Scope: *scope, Settings: *revision, Current: current,
		Build: build, Executables: pair}, nil
}
