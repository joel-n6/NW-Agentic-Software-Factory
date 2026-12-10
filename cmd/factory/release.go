package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
)

func releaseCommand(ctx context.Context, args []string, help io.Writer) (any, error) {
	var result control.ReleaseGeneration
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(help, "Usage: factory release <status|activate|rollback|verify-merge|verify-archive> [options]")
		return result, flag.ErrHelp
	}
	operation := args[0]
	if operation == "verify-archive" {
		return releaseVerifyArchive(ctx, args[1:], help)
	}
	if operation == "verify-merge" {
		return releaseVerifyMerge(ctx, args[1:], help)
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
