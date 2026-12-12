package main

import (
	"context"
	"flag"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseBuildStatus(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	run := flags.Uint64("run-id", 0, "Exact Actions run ID")
	attempt := flags.Uint64("attempt", 0, "Exact Actions attempt number")
	scope := releaseScopeFlags(flags)
	var directory string
	var verifier *selectedArchiveVerifier
	if operation == "verify-build" {
		verifier = selectedArchiveFlags(flags)
		flags.StringVar(&directory, "download-dir", "", "Absolute directory containing the downloaded archive, checksum and SPDX inventory")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) || *run == 0 ||
		*attempt == 0 || (operation == "verify-build" && directory == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the settings scope, exact workflow run attempt and applicable download directory")
	}
	if operation == "build-status" {
		return providerconfig.ObserveSelectedBuild(ctx, *settings, *scope, *revision, *run, *attempt)
	}
	return verifySelectedArchive(ctx, *settings, *scope, *revision, *run, *attempt, directory, verifier)
}

type selectedArchiveVerifier struct {
	binary string
	sha256 string
}

func selectedArchiveFlags(flags *flag.FlagSet) *selectedArchiveVerifier {
	var pin selectedArchiveVerifier
	flags.StringVar(&pin.binary, "gh-binary", "", "Independently reviewed absolute path to the GitHub CLI executable")
	flags.StringVar(&pin.sha256, "gh-sha256", "", "Independently reviewed SHA-256 of the GitHub CLI executable")
	return &pin
}

func verifySelectedArchive(ctx context.Context, settings string, scope contracts.Scope, revision string, run, attempt uint64,
	directory string, verifier *selectedArchiveVerifier) (out github.VerifiedCandidateArchive, err error) {
	if !filepath.IsAbs(verifier.binary) || filepath.Clean(verifier.binary) != verifier.binary || !contracts.IsDigest(verifier.sha256) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the reviewed absolute GitHub CLI path and digest")
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		return out, contracts.Reject(contracts.CodeInvalid, "supply GH_TOKEN or GITHUB_TOKEN for isolated GitHub CLI verification")
	}
	observe := func() (github.ReleaseBuild, error) {
		return providerconfig.ObserveSelectedBuild(ctx, settings, scope, revision, run, attempt)
	}
	build, err := observe()
	if err != nil {
		return out, err
	}
	if build.State != "artifact_observed" {
		return out, contracts.Reject(contracts.CodeConflict, "the selected build has no matching available artifact")
	}
	verified, err := github.VerifyCandidateArchive(ctx, build, directory, verifier.binary, verifier.sha256, token)
	if err != nil {
		return out, err
	}
	current, err := observe()
	if err != nil {
		return out, err
	}
	current.ObservedAt = build.ObservedAt
	if current != build {
		return out, contracts.Reject(contracts.CodeConflict, "the candidate build changed during attestation verification")
	}
	return verified, nil
}

func releaseBuildDispatch(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	app := flags.String("installation", "", "Reviewed dedicated Actions-only App installation pins")
	scope := releaseScopeFlags(flags)
	var approved string
	if operation == "dispatch-build" {
		flags.StringVar(&approved, "plan-sha256", "", "Digest of the reviewed build plan; read the App JWT from stdin")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || *app == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		(operation == "dispatch-build" && !contracts.IsDigest(approved)) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the exact settings scope, revision, installation and applicable approved plan")
	}
	var installation github.AppInstallationTarget
	if err := jsoninput.Load(*app, &installation); err != nil {
		return nil, err
	}
	receipt, err := providerconfig.ReadCurrentCandidateSelection(*settings, *scope, *revision, time.Now())
	if err != nil {
		return nil, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() || receipt.Selection.Proposal.Branch != "main" {
		return nil, contracts.Reject(contracts.CodeConflict, "a dated signed selection is required for the protected main workflow")
	}
	p := receipt.Selection.Proposal
	selected, err := contracts.Digest(receipt)
	if err != nil {
		return nil, err
	}
	plan := github.CandidateBuildPlan{SchemaVersion: contracts.Version, Scope: *scope, Repository: p.Repository,
		Settings: *revision, Revision: p.Revision, Cutoff: p.Window.Cutoff, Selection: selected, Installation: installation}
	intent, err := plan.Intent()
	if err != nil {
		return nil, err
	}
	digest, err := contracts.Digest(plan)
	if err != nil {
		return nil, err
	}
	if approved != "" && approved != digest {
		return nil, contracts.Reject(contracts.CodeConflict, "dispatch requires the exact approved build plan digest")
	}
	current, err := assessCandidateSelection(ctx, *settings, *revision, *scope, time.Now, liveCandidateSelectionReaders())
	if err != nil {
		return nil, err
	}
	if current.Selection != receipt.Selection {
		return nil, contracts.Reject(contracts.CodeConflict, "the current reviews differ from the signed candidate selection")
	}
	if approved == "" {
		return struct {
			Plan   github.CandidateBuildPlan `json:"plan"`
			SHA256 string                    `json:"plan_sha256"`
			Intent string                    `json:"intent"`
		}{Plan: plan, SHA256: digest, Intent: intent}, nil
	}
	return github.DispatchCandidateBuild(ctx, plan, os.Stdin, func(ctx context.Context) (bool, error) {
		return providerconfig.ReserveCandidateBuild(ctx, *settings, plan, time.Now)
	})
}
