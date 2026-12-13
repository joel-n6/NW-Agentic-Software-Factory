package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/reviewevidence"
)

func releaseCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	var result control.ReleaseGeneration
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory release <status|activate|plan-activation|rollback|verify-merge|human-merge-status|self-development-evidence|review-status|saved-reviews|inspect-code|inspect-hosted-security|inspect-security|prepare-disposition|verify-disposition|retain-disposition|merge-review-gate|merge-protection-status|plan-review-checks|publish-review-check|window|propose|watch|plan-candidate-selection|select-candidate|plan-build|dispatch-build|build-status|verify-build|verify-archive|plan-publication|authorize-publication|plan-preview-draft|stage-preview|plan-preview-asset|upload-preview-asset|plan-preview-promotion|promote-preview|publication-status> [options]")
		return result, flag.ErrHelp
	}
	operation := args[0]
	if operation == "plan-activation" {
		return releaseActivationPlan(ctx, args[1:], help)
	}
	if operation == "verify-archive" {
		return releaseVerifyArchive(ctx, args[1:], help)
	}
	if operation == "verify-merge" {
		return releaseVerifyMerge(ctx, args[1:], help)
	}
	if operation == "review-status" {
		return releaseReviewStatus(ctx, args[1:], help)
	}
	if operation == "saved-reviews" {
		return releaseSavedReviews(ctx, args[1:], help)
	}
	if operation == "inspect-security" {
		return releaseInspectSecurity(args[1:], help)
	}
	if operation == "inspect-code" {
		return releaseInspectCode(args[1:], help)
	}
	if operation == "inspect-hosted-security" || operation == "prepare-disposition" || operation == "verify-disposition" || operation == "retain-disposition" || operation == "merge-review-gate" ||
		operation == "plan-review-checks" || operation == "publish-review-check" {
		return releaseDisposition(ctx, operation, args[1:], help)
	}
	if operation == "window" {
		return releaseWindow(args[1:], help)
	}
	if operation == "propose" {
		return releasePropose(ctx, args[1:], help)
	}
	if operation == "plan-candidate-selection" || operation == "select-candidate" {
		return releaseCandidateSelection(ctx, operation, args[1:], help)
	}
	if operation == "build-status" || operation == "verify-build" {
		return releaseBuildStatus(ctx, operation, args[1:], help)
	}
	if operation == "plan-build" || operation == "dispatch-build" {
		return releaseBuildDispatch(ctx, operation, args[1:], help)
	}
	if operation == "plan-publication" || operation == "authorize-publication" {
		return releasePublication(ctx, operation, args[1:], help)
	}
	if operation == "self-development-evidence" {
		return releaseSelfDevelopment(ctx, args[1:], help)
	}
	if operation == "human-merge-status" {
		return releaseHumanMerge(ctx, args[1:], help)
	}
	if operation == "merge-protection-status" {
		return releaseMergeProtection(ctx, args[1:], help)
	}
	if operation == "publication-status" {
		return releasePublicationStatus(ctx, args[1:], help)
	}
	if operation == "plan-preview-draft" || operation == "stage-preview" {
		return releaseStage(ctx, operation, args[1:], help)
	}
	if operation == "plan-preview-promotion" || operation == "promote-preview" {
		return releasePreviewPromotion(ctx, operation, args[1:], help)
	}
	if operation == "plan-preview-asset" || operation == "upload-preview-asset" {
		return releaseAsset(ctx, operation, args[1:], help)
	}
	flags := flag.NewFlagSet(operation, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	var root string
	var change control.ReleaseSwitch
	flags.StringVar(&root, "root", "", "Canonical private installation root")
	switch operation {
	case "status":
	case "activate":
		flags.StringVar(&change.FactoryPath, "factory", "", "Absolute factory executable from the verified release")
		flags.StringVar(&change.FactoryDPath, "factoryd", "", "Absolute factoryd executable from the verified release")
		flags.StringVar(&change.FactorySHA256, "factory-sha256", "", "Verified SHA-256 of factory")
		flags.StringVar(&change.FactoryDSHA256, "factoryd-sha256", "", "Verified SHA-256 of factoryd")
	case "rollback":
		flags.StringVar(&change.RollbackGenerationSHA256, "to-generation", "", "Previously activated generation in this installation")
	default:
		return result, contracts.Reject(contracts.CodeInvalid, "unknown release operation")
	}
	if operation != "status" {
		flags.StringVar(&change.ExpectedGenerationSHA256, "expect-generation", "", "Expected current generation SHA-256")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintf(help, "Usage: factory release %s [options]\n", operation)
			flags.PrintDefaults()
			return result, err
		}
		return result, contracts.Reject(contracts.CodeInvalid, err.Error())
	}
	if flags.NArg() != 0 || root == "" || (operation != "status" && !contracts.IsDigest(change.ExpectedGenerationSHA256)) ||
		(operation == "activate" && (change.FactoryPath == "" || change.FactoryDPath == "" ||
			!contracts.IsDigest(change.FactorySHA256) || !contracts.IsDigest(change.FactoryDSHA256))) ||
		(operation == "rollback" && !contracts.IsDigest(change.RollbackGenerationSHA256)) {
		return result, contracts.Reject(contracts.CodeInvalid, "supply the required release paths and SHA-256 pins")
	}
	installation, release, err := control.PinRunningInstallation(ctx, "factory")
	if err != nil {
		return result, err
	}
	if operation == "status" {
		defer release()
		return control.ReadRelease(ctx, root)
	}
	release()
	// The exclusive switch rechecks the expected generation under its own lock.
	// The installed caller can supply only the generation it just validated.
	if installation != nil && (root != installation.Root() || change.ExpectedGenerationSHA256 != installation.GenerationSHA256()) {
		return result, contracts.Reject(contracts.CodeConflict, "installed release changes require the current generation of this installation")
	}
	return control.SwitchRelease(ctx, root, change)
}

func releaseInspectCode(args []string, help io.Writer) (reviewevidence.CodeEvidence, error) {
	flags := flag.NewFlagSet("release inspect-code", flag.ContinueOnError)
	flags.SetOutput(help)
	var input reviewevidence.CodeTarget
	flags.StringVar(&input.Directory, "artifacts", "", "Absolute private Codex CLI review capture directory")
	flags.StringVar(&input.Base, "base", "", "Exact reviewed PR base revision")
	flags.StringVar(&input.Head, "head", "", "Exact reviewed PR head revision")
	flags.StringVar(&input.Version, "producer-version", "", "Independently reviewed Codex CLI version")
	flags.StringVar(&input.ProvenanceSHA256, "provenance-sha256", "", "Independently retained starting receipt hash")
	flags.StringVar(&input.CompletionSHA256, "completion-sha256", "", "Independently retained completion receipt hash")
	if err := flags.Parse(args); err != nil {
		return reviewevidence.CodeEvidence{}, err
	}
	if flags.NArg() != 0 {
		return reviewevidence.CodeEvidence{}, contracts.Reject(contracts.CodeInvalid, "unexpected code evidence argument")
	}
	return reviewevidence.InspectCode(input)
}

func releaseInspectSecurity(args []string, help io.Writer) (reviewevidence.SecurityEvidence, error) {
	flags := flag.NewFlagSet("release inspect-security", flag.ContinueOnError)
	flags.SetOutput(help)
	var input reviewevidence.SecurityTarget
	flags.StringVar(&input.Directory, "artifacts", "", "Absolute private Codex Security artifact directory")
	flags.StringVar(&input.Base, "base", "", "Exact reviewed PR base revision")
	flags.StringVar(&input.Head, "head", "", "Exact reviewed PR head revision")
	flags.StringVar(&input.Producer, "producer-version", "", "Independently reviewed Codex Security plugin version")
	flags.StringVar(&input.ManifestSHA256, "manifest-sha256", "", "SHA-256 retained independently after the scan")
	if err := flags.Parse(args); err != nil {
		return reviewevidence.SecurityEvidence{}, err
	}
	if flags.NArg() != 0 {
		return reviewevidence.SecurityEvidence{}, contracts.Reject(contracts.CodeInvalid, "unexpected security evidence argument")
	}
	return reviewevidence.InspectSecurity(input)
}

func releaseWindow(args []string, help io.Writer) (providerconfig.ReleaseCalendar, error) {
	flags := flag.NewFlagSet("release window", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only factory settings directory")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return providerconfig.ReleaseCalendar{}, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil {
		return providerconfig.ReleaseCalendar{}, contracts.Reject(contracts.CodeInvalid, "supply the settings directory and exact repository scope")
	}
	snapshot, err := providerconfig.Load(*settings)
	if err != nil {
		return providerconfig.ReleaseCalendar{}, err
	}
	return snapshot.ReleaseCalendar(*scope, time.Now())
}

func releaseScopeFlags(flags *flag.FlagSet) *contracts.Scope {
	var scope contracts.Scope
	flags.StringVar(&scope.ProjectID, "project", "", "Enrolled project ID")
	flags.StringVar(&scope.RepositoryID, "repository", "", "Enrolled repository ID")
	flags.StringVar(&scope.SourceID, "source", "", "Enrolled task source ID")
	return &scope
}

func releaseSavedReviews(ctx context.Context, args []string, help io.Writer) (github.ReviewGateReport, error) {
	var out github.ReviewGateReport
	flags := flag.NewFlagSet("release saved-reviews", flag.ContinueOnError)
	reads := reviewReadFlags(flags)
	flags.SetOutput(help)
	path := flags.String("settings", "", "Absolute owner-only factory settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || *path == "" || !contracts.IsDigest(*revision) || scope.Validate() != nil {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the settings directory, revision and exact repository scope")
	}
	target, err := providerconfig.ReviewTarget(*path, *scope, *revision, time.Now())
	if err != nil {
		return out, err
	}
	ctx, cleanup, err := reads.open(ctx, target.Repository)
	if err != nil {
		return out, err
	}
	defer cleanup()
	out, err = github.ObserveMergedReviewGates(ctx, target)
	if err != nil {
		return github.ReviewGateReport{}, err
	}
	current, err := providerconfig.ReviewTarget(*path, *scope, *revision, time.Now())
	if err != nil || current != target {
		return github.ReviewGateReport{}, providerconfig.ErrConflict
	}
	return out, nil
}

func releaseReviewStatus(ctx context.Context, args []string, help io.Writer) (github.ReviewGateReport, error) {
	flags := flag.NewFlagSet("release review-status", flag.ContinueOnError)
	reads := reviewReadFlags(flags)
	flags.SetOutput(help)
	enrollmentPath := flags.String("enrollment", "", "Local reviewed enrollment")
	targetPath := flags.String("target", "", "Exact pull request and trusted reviewer checks JSON")
	var out github.ReviewGateReport
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || *enrollmentPath == "" || *targetPath == "" {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the enrollment and exact review target")
	}
	var enrollment contracts.Enrollment
	if err := jsoninput.Load(*enrollmentPath, &enrollment); err != nil {
		return out, err
	}
	var target github.ReviewGateTarget
	if err := jsoninput.Load(*targetPath, &target); err != nil {
		return out, err
	}
	if err := target.Validate(enrollment); err != nil {
		return out, err
	}
	ctx, cleanup, err := reads.open(ctx, contracts.PublicGitHubRepository{Owner: target.Pull.Owner, Name: target.Pull.Repository, ID: target.Pull.RepositoryID})
	if err != nil {
		return out, err
	}
	defer cleanup()
	return github.ObserveReviewGates(ctx, enrollment, target)
}

func releaseVerifyMerge(ctx context.Context, args []string, help io.Writer) (candidate.ReviewedMergeProof, error) {
	flags := flag.NewFlagSet("verify-merge", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var proof candidate.ReviewedMerge
	flags.StringVar(&proof.Repository, "repository", "", "Absolute path to a trusted checkout with the observed merge object")
	flags.StringVar(&proof.Bundle, "bundle", "", "Absolute path to the private reviewed candidate bundle")
	flags.StringVar(&proof.BundleSHA256, "bundle-sha256", "", "Independently reviewed bundle SHA-256")
	flags.StringVar(&proof.Base, "base", "", "Exact enrolled base commit")
	flags.StringVar(&proof.Candidate, "candidate", "", "Exact reviewed candidate commit")
	flags.StringVar(&proof.Merge, "merge", "", "Exact independently observed protected merge commit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintln(help, "Usage: factory release verify-merge [options]")
			flags.PrintDefaults()
			return candidate.ReviewedMergeProof{}, err
		}
		return candidate.ReviewedMergeProof{}, contracts.Reject(contracts.CodeInvalid, "supply the exact merge verification paths and identities")
	}
	if flags.NArg() != 0 {
		return candidate.ReviewedMergeProof{}, contracts.Reject(contracts.CodeInvalid, "supply the exact merge verification paths and identities")
	}
	return candidate.VerifyReviewedMerge(ctx, proof)
}

func writeReviewedMergeProof(ctx context.Context, encoder *json.Encoder, proof candidate.ReviewedMergeProof) error {
	var writeErr error
	if ctx.Err() == nil {
		writeErr = encoder.Encode(proof)
	}
	switch ctx.Err() {
	case context.Canceled:
		return contracts.WithCause(contracts.CodeCanceled, "reviewed merge receipt publication was canceled", context.Canceled)
	case context.DeadlineExceeded:
		return contracts.WithCause(contracts.CodeExpired, "reviewed merge receipt publication deadline elapsed", context.DeadlineExceeded)
	default:
		return writeErr
	}
}
