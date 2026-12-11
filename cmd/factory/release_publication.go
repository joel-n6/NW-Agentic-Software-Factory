package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releasePublicationStatus(ctx context.Context, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release publication-status", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the settings directory, exact scope and current revision")
	}
	return providerconfig.ObserveApprovedPublication(ctx, *settings, *scope, *revision)
}

func releasePublication(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	run := flags.Uint64("run-id", 0, "Exact Actions run ID")
	attempt := flags.Uint64("attempt", 0, "Exact Actions attempt number")
	directory := flags.String("download-dir", "", "Absolute directory containing the downloaded archive, checksum and SPDX inventory")
	tag := flags.String("tag", "", "Proposed preview tag, for example v0.1.0-alpha.1")
	notesFile := flags.String("notes", "", "Reviewed UTF-8 release notes file")
	scope := releaseScopeFlags(flags)
	verifier := selectedArchiveFlags(flags)
	var signatureFile string
	if operation == "authorize-publication" {
		flags.StringVar(&signatureFile, "signature", "", "JSON string containing the Base64 Ed25519 publisher signature")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) || *run == 0 ||
		*attempt == 0 || *directory == "" || !providerconfig.ValidPreviewTag(*tag) || *notesFile == "" ||
		(operation == "authorize-publication" && signatureFile == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the exact settings scope, build, notes and a valid prerelease tag")
	}
	notes, err := jsoninput.ReadUTF8(*notesFile)
	if err != nil || len(bytes.TrimSpace(notes)) == 0 || bytes.ContainsRune(notes, 0) {
		return nil, contracts.Reject(contracts.CodeInvalid, "release notes must be a nonempty UTF-8 file without NUL bytes")
	}
	var signature string
	if signatureFile != "" {
		if err := jsoninput.Load(signatureFile, &signature); err != nil {
			return nil, err
		}
		if signature == "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "supply the release publisher signature")
		}
	}
	selected, target, policy, err := providerconfig.CandidateSelectionTarget(*settings, *scope, *revision, time.Now())
	if err != nil {
		return nil, err
	}
	if policy.ReleasePublisher == nil {
		return nil, providerconfig.ErrDenied
	}
	build, err := verifySelectedArchive(ctx, *settings, *scope, *revision, *run, *attempt, *directory, verifier)
	if err != nil {
		return nil, err
	}
	report, err := github.ObserveMergedReviewGates(ctx, target)
	if err != nil {
		return nil, err
	}
	receipt, err := providerconfig.ReadCurrentCandidateSelection(*settings, *scope, *revision, time.Now())
	if err != nil {
		return nil, err
	}
	if !selectedReviewsMatch(report, target) || receipt == nil || receipt.Selection.Proposal != selected ||
		receipt.Selection.CodeCheck != report.Code.Check.ID || receipt.Selection.SecurityCheck != report.Security.Check.ID {
		return nil, contracts.Reject(contracts.CodeConflict, "release approval requires the two reviews in the signed selection")
	}
	plan, err := providerconfig.PlanReleasePublication(*settings, *scope, *revision, *tag, contracts.SHA256(notes), build, time.Now())
	if err != nil || signature == "" {
		return plan, err
	}
	record := providerconfig.ReleasePublicationApproval{Publication: plan.Publication, Signature: signature}
	if err := providerconfig.RecordPublicationApproval(ctx, *settings, record, time.Now); err != nil {
		return nil, err
	}
	return record, nil
}
