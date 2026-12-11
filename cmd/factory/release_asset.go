package main

import (
	"context"
	"flag"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseAsset(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	directory := flags.String("download-dir", "", "Absolute directory containing the verified files")
	releaseID := flags.Uint64("release-id", 0, "Exact staged GitHub release ID")
	role := flags.String("asset", "", "One file to upload: archive, checksum, or sbom")
	scope := releaseScopeFlags(flags)
	var approved string
	if operation == "upload-preview-asset" {
		flags.StringVar(&approved, "plan-sha256", "", "Digest of the approved asset plan; read the staged App JWT on stdin")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		*directory == "" || *releaseID == 0 || *role == "" || (operation == "upload-preview-asset" && !contracts.IsDigest(approved)) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the exact settings scope, staged release, asset and applicable plan digest")
	}
	plan, stagedAt, err := providerconfig.PlanPreviewAsset(*settings, *scope, *revision, *role, *releaseID, time.Now())
	if err != nil {
		return nil, err
	}
	digest, err := contracts.Digest(plan)
	if err != nil {
		return nil, err
	}
	if approved == "" {
		if err := github.CheckPreviewAsset(ctx, plan, *directory); err != nil {
			return nil, err
		}
		return struct {
			Plan   github.PreviewAssetPlan `json:"plan"`
			SHA256 string                  `json:"plan_sha256"`
		}{Plan: plan, SHA256: digest}, nil
	}
	if approved != digest {
		return nil, contracts.Reject(contracts.CodeConflict, "upload requires the exact approved asset plan digest")
	}
	observed, err := github.UploadPreviewAsset(ctx, plan, *directory, stagedAt, os.Stdin,
		func(ctx context.Context, acquire bool) (time.Time, bool, error) {
			return providerconfig.PreviewAssetReservation(ctx, *settings, plan, acquire, time.Now)
		})
	if err != nil || observed.State != "asset_observed" {
		return observed, err
	}
	if err := providerconfig.RetainPreviewAsset(ctx, *settings, plan, observed, time.Now); err != nil {
		return nil, err
	}
	return observed, nil
}
