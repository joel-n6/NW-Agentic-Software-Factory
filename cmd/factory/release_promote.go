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

func releasePreviewPromotion(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	releaseID := flags.Uint64("release-id", 0, "Exact staged GitHub release ID")
	scope := releaseScopeFlags(flags)
	var approved string
	var exclusive bool
	if operation == "promote-preview" {
		flags.StringVar(&approved, "plan-sha256", "", "Reviewed promotion plan digest; read the staging App JWT on stdin")
		flags.BoolVar(&exclusive, "exclusive-write-window", false, "Confirm control of all writes to the draft, tag and assets during promotion")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply settings, scope and the exact staged release ID")
	}
	if operation == "promote-preview" && (!contracts.IsDigest(approved) || !exclusive) {
		return nil, contracts.Reject(contracts.CodeInvalid, "promotion requires the reviewed plan digest and an exclusive write window")
	}
	plan, err := providerconfig.PlanPreviewPromotion(ctx, *settings, *scope, *revision, *releaseID, time.Now)
	if err != nil {
		return nil, err
	}
	digest, err := contracts.Digest(plan)
	if err != nil {
		return nil, err
	}
	if operation == "promote-preview" {
		if digest != approved {
			return nil, contracts.Reject(contracts.CodeConflict, "publication requires the exact reviewed promotion plan digest")
		}
		return github.PromotePreview(ctx, plan, os.Stdin, func(ctx context.Context, acquire bool) (time.Time, bool, error) {
			return providerconfig.PreviewPromotionReservation(ctx, *settings, plan, acquire, time.Now)
		})
	}
	return struct {
		Plan   github.PreviewPromotionPlan `json:"plan"`
		SHA256 string                      `json:"plan_sha256"`
	}{Plan: plan, SHA256: digest}, nil
}
