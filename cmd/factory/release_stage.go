package main

import (
	"context"
	"flag"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseStage(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	app := flags.String("installation", "", "Reviewed dedicated Contents-only App installation pins")
	bot := flags.Uint64("bot-id", 0, "Exact GitHub App bot account ID")
	notesFile := flags.String("notes", "", "Exact reviewed release notes file")
	scope := releaseScopeFlags(flags)
	var approved string
	if operation == "stage-preview" {
		flags.StringVar(&approved, "plan-sha256", "", "Digest of the reviewed draft plan; read App JWT from stdin")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		*app == "" || *bot == 0 || *notesFile == "" || (operation == "stage-preview" && !contracts.IsDigest(approved)) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the exact settings scope, installation, bot, notes and applicable plan digest")
	}
	var installation github.AppInstallationTarget
	if err := jsoninput.Load(*app, &installation); err != nil {
		return nil, err
	}
	notes, err := jsoninput.ReadUTF8(*notesFile)
	if err != nil {
		return nil, err
	}
	receipt, err := providerconfig.ReadCurrentPublicationApproval(*settings, *scope, *revision, time.Now())
	if err != nil {
		return nil, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() || contracts.SHA256(notes) != receipt.Publication.NotesSHA256 {
		return nil, contracts.Reject(contracts.CodeConflict, "a dated publication approval and the exact reviewed notes are required")
	}
	p := receipt.Publication
	approval, err := contracts.Digest(receipt)
	if err != nil {
		return nil, err
	}
	plan := github.PreviewDraftPlan{SchemaVersion: contracts.Version, Scope: p.Scope, Settings: p.Settings,
		Repository: p.Build.Repository, Revision: p.Build.Revision, Tag: p.Tag, NotesSHA256: p.NotesSHA256,
		Approval: approval, Installation: installation, BotID: *bot}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	digest, err := contracts.Digest(plan)
	if err != nil {
		return nil, err
	}
	if approved != "" && approved != digest {
		return nil, contracts.Reject(contracts.CodeConflict, "draft staging requires the exact approved plan")
	}
	reservation := func(ctx context.Context, acquire bool) (time.Time, bool, error) {
		return providerconfig.PreviewDraftReservation(ctx, *settings, plan, acquire, time.Now)
	}
	previous, _, err := reservation(ctx, false)
	if err != nil {
		return nil, err
	}
	// Readback of a reserved effect is still available if the source
	// artifact expires later. A new draft attempt requires a fresh read.
	if previous.IsZero() {
		build, err := providerconfig.ObserveSelectedBuild(ctx, *settings, *scope, *revision, p.Build.RunID, p.Build.Attempt)
		if err != nil {
			return nil, err
		}
		if build.State != "artifact_observed" || !build.Repository.Same(p.Build.Repository) || build.Revision != p.Build.Revision ||
			build.ArtifactID != p.Build.ArtifactID {
			return nil, contracts.Reject(contracts.CodeConflict, "the release approval's build artifact is unavailable or changed")
		}
		selected, err := providerconfig.ReadCurrentCandidateSelection(*settings, *scope, *revision, time.Now())
		if err != nil {
			return nil, err
		}
		target, err := providerconfig.ReviewTarget(*settings, *scope, *revision, time.Now())
		if err != nil {
			return nil, err
		}
		report, err := github.ObserveMergedReviewGates(ctx, target)
		if err != nil {
			return nil, err
		}
		if selected == nil || !selectedReviewsMatch(report, target) ||
			selected.Selection.CodeCheck != report.Code.Check.ID || selected.Selection.SecurityCheck != report.Security.Check.ID {
			return nil, contracts.Reject(contracts.CodeConflict, "draft staging requires the current reviews in the signed selection")
		}
	}
	if approved == "" {
		return struct {
			Plan   github.PreviewDraftPlan `json:"plan"`
			SHA256 string                  `json:"plan_sha256"`
		}{Plan: plan, SHA256: digest}, nil
	}
	out, err := github.StagePreviewDraft(ctx, plan, notes, os.Stdin, reservation)
	if err == nil && out.State == "draft_observed" {
		err = providerconfig.RetainStagedPreviewDraft(ctx, *settings, plan, out.ReleaseID, time.Now)
	}
	return out, err
}
