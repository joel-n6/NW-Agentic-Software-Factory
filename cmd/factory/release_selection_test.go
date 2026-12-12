package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestCandidateSelectionRequiresCurrentSourceReviewsAndSelector(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	publisherPublic, publisherPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100}
	scope := contracts.Scope{ProjectID: "test", RepositoryID: "a", SourceID: "native"}
	profiles := contracts.ReviewProfiles{
		Code:     contracts.ReviewCheck{AppID: 20, Name: "Code review"},
		Security: contracts.ReviewCheck{AppID: 21, Name: "Security review"},
	}
	policy := providerconfig.ReleasePolicy{GitHub: &repo, Branch: "main", Strategy: "squash", Reviews: &profiles,
		IndependentReviewer: &contracts.GitHubReviewer{Login: "reviewer", ID: 32},
		CandidateSelector:   &contracts.LocalReviewAuthority{Principal: "selector", PublicKey: base64.StdEncoding.EncodeToString(public)},
		ReleasePublisher:    &contracts.LocalReviewAuthority{Principal: "publisher", PublicKey: base64.StdEncoding.EncodeToString(publisherPublic)},
		Schedule:            &providerconfig.PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "UTC"},
	}
	config := providerconfig.Empty()
	config.Repositories = []providerconfig.Repository{{Scope: scope, Allowed: []string{}, Release: &policy}}
	settings, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	clock := cutoff.Add(time.Minute)
	now := func() time.Time { return clock }
	proposal := providerconfig.ScheduledProposal{
		SchemaVersion: contracts.Version, Scope: scope, Settings: settings.Revision,
		Window: providerconfig.ReleaseWindow{Number: 1, Cutoff: cutoff}, Repository: repo, Branch: "main",
		Revision: contracts.SHA256([]byte("integration")), PullID: 22, PullNumber: 23,
		PullHead: contracts.SHA256([]byte("head")), MergedAt: cutoff.Add(-time.Minute), ObservedAt: clock,
	}
	if _, created, err := providerconfig.RecordProposal(t.Context(), dir, proposal, now); err != nil || !created {
		t.Fatalf("save fixture proposal: %v", err)
	}
	complete := proposal.MergedAt.Add(-time.Minute)
	gate := func(pin contracts.ReviewCheck, id uint64) github.ReviewGateResult {
		return github.ReviewGateResult{Expected: pin, State: "check_succeeded", Check: &github.Check{
			ID: id, Name: pin.Name, AppID: pin.AppID, HeadSHA: proposal.PullHead, CompletedAt: &complete,
			Status: "completed", Conclusion: "success",
		}}
	}
	report := github.ReviewGateReport{State: "reviews_passed", Scope: scope, RepositoryID: repo.ID,
		PullID: proposal.PullID, PullNumber: proposal.PullNumber, HeadSHA: proposal.PullHead,
		IntegrationSHA: proposal.Revision, Code: gate(profiles.Code, 30), Security: gate(profiles.Security, 31)}
	tip := github.ReleaseSource{State: "source_observed", Repository: repo, Branch: "main", Revision: proposal.Revision,
		PullID: proposal.PullID, PullNumber: proposal.PullNumber, PullHead: proposal.PullHead, MergedAt: &proposal.MergedAt}
	reviews := func(context.Context, contracts.MergedReviewTarget) (github.ReviewGateReport, error) {
		return report, nil
	}
	source := func(context.Context, contracts.PublicGitHubRepository, string, string) (github.ReleaseSource, error) {
		return tip, nil
	}
	approval := github.Review{ID: 33, ReviewerID: 32, State: "APPROVED", CommitSHA: proposal.PullHead, SubmittedAt: complete}
	human := func(_ context.Context, target github.HumanMergeTarget, verifyIdentity bool) (github.HumanMergeObservation, error) {
		want := github.HumanMergeTarget{Scope: scope, Settings: settings.Revision, Repository: repo, Branch: "main",
			PullID: proposal.PullID, PullNumber: proposal.PullNumber, Head: proposal.PullHead, Merge: proposal.Revision, ReviewerID: 32}
		if target != want {
			t.Fatalf("human review was checked for a different release candidate: %+v", target)
		}
		if !verifyIdentity {
			return github.HumanMergeObservation{State: "hold", Reason: "exact_merge_identity_unavailable"}, nil
		}
		return github.HumanMergeObservation{State: "approval_observed", Target: target, AuthorID: 34,
			MergedByID: 35, Approval: &approval, MergedAt: &proposal.MergedAt}, nil
	}
	selectWith := func(signature string) (any, error) {
		return selectCandidate(t.Context(), dir, settings.Revision, scope, signature, now,
			candidateSelectionReaders{source: source, reviews: reviews, human: human})
	}
	out, err := selectWith("")
	if err != nil {
		t.Fatal(err)
	}
	plan := out.(providerconfig.CandidateSelectionPlan)
	raw, err := base64.StdEncoding.Strict().DecodeString(plan.Message)
	if err != nil {
		t.Fatal(err)
	}
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
	for _, mutate := range []func() func(){
		func() func() {
			original := report.Security.Check.ID
			report.Security.Check.ID++
			return func() { report.Security.Check.ID = original }
		},
		func() func() {
			report.Security.Check.Conclusion = "failure"
			return func() { report.Security.Check.Conclusion = "success" }
		},
		func() func() {
			report.Code.Check.HeadSHA = proposal.Revision
			return func() { report.Code.Check.HeadSHA = proposal.PullHead }
		},
		func() func() {
			tip.Revision = contracts.SHA256([]byte("advanced tip"))
			return func() { tip.Revision = proposal.Revision }
		},
		func() func() {
			approval.ReviewerID++
			return func() { approval.ReviewerID-- }
		},
		func() func() {
			approval.CommitSHA = proposal.Revision
			return func() { approval.CommitSHA = proposal.PullHead }
		},
		func() func() {
			approval.SubmittedAt = proposal.MergedAt.Add(time.Second)
			return func() { approval.SubmittedAt = complete }
		},
	} {
		restore := mutate()
		_, err := selectWith(signature)
		restore()
		if err == nil {
			t.Fatal("changed source or reviews could consume the prior signature")
		}
	}
	if got, err := providerconfig.ReadCandidateSelection(dir, settings, proposal); got != nil || err != nil {
		t.Fatalf("refusal left a selection: %v, %v", got, err)
	}
	recordedAt := clock
	if _, err := selectWith(signature); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	if _, err := selectWith(signature); err != nil {
		t.Fatal(err)
	}
	record, err := providerconfig.ReadCandidateSelection(dir, settings, proposal)
	if err != nil || record == nil || record.Selection != plan.Selection || !record.RecordedAt.Equal(recordedAt) {
		t.Fatalf("signed selection was not recovered: %v, %v", record, err)
	}
	digest, err := contracts.Digest(record)
	if err != nil {
		t.Fatal(err)
	}
	build := github.CandidateBuildPlan{SchemaVersion: contracts.Version, Scope: scope, Repository: repo,
		Settings: settings.Revision, Revision: proposal.Revision, Cutoff: proposal.Window.Cutoff, Selection: digest,
		Installation: github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 21, InstallationID: 22, AccountID: 23},
	}
	altered := build
	altered.Selection = contracts.SHA256([]byte("another selection"))
	if ok, err := providerconfig.ReserveCandidateBuild(t.Context(), dir, altered, now); ok || !errors.Is(err, providerconfig.ErrConflict) {
		t.Fatalf("wrong selection reached reservation: %t, %v", ok, err)
	}
	for _, want := range []bool{true, false} {
		if ok, err := providerconfig.ReserveCandidateBuild(t.Context(), dir, build, now); ok != want || err != nil {
			t.Fatalf("did not preserve one durable reservation: %t, %v", ok, err)
		}
	}
	t.Run("release publication approval", func(t *testing.T) {
		archive := github.VerifiedCandidateArchive{SchemaVersion: contracts.Version, Repository: repo, Revision: proposal.Revision,
			RunID: 42, Attempt: 1, ArtifactID: 50, ArchiveSHA256: contracts.SHA256([]byte("archive content")),
			SBOMSHA256: contracts.SHA256([]byte("SPDX inventory"))}
		notes := contracts.SHA256([]byte("release notes"))
		makeApproval := func(tag string, signer ed25519.PrivateKey) providerconfig.ReleasePublicationApproval {
			t.Helper()
			p, err := providerconfig.PlanReleasePublication(dir, scope, settings.Revision, tag, notes, archive, clock)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := base64.StdEncoding.Strict().DecodeString(p.Message)
			if err != nil {
				t.Fatal(err)
			}
			return providerconfig.ReleasePublicationApproval{Publication: p.Publication,
				Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(signer, raw))}
		}
		recased := archive
		recased.Repository.Owner, recased.Repository.Name = "Fixture", "Release"
		if p, err := providerconfig.PlanReleasePublication(dir, scope, settings.Revision, "v0.1.0-alpha.1", notes, recased, clock); err != nil ||
			p.Publication.Build.Repository != repo {
			t.Fatalf("a build pinned with different name case was not planned under the saved repository: %+v, %v", p.Publication.Build.Repository, err)
		}
		otherID := archive
		otherID.Repository.ID++
		if _, err := providerconfig.PlanReleasePublication(dir, scope, settings.Revision, "v0.1.0-alpha.1", notes, otherID, clock); !errors.Is(err, providerconfig.ErrInvalid) {
			t.Fatalf("a build from another repository ID was planned: %v", err)
		}
		approval := makeApproval("v0.1.0-alpha.1", publisherPrivate)
		refuse := func(approval providerconfig.ReleasePublicationApproval, want error) {
			t.Helper()
			if err := providerconfig.RecordPublicationApproval(t.Context(), dir, approval, now); !errors.Is(err, want) {
				t.Fatalf("publication changed state with incorrect approval: %v", err)
			}
		}
		refuse(makeApproval("v0.1.0-alpha.1", private), providerconfig.ErrDenied)
		modified := approval
		modified.Publication.NotesSHA256 = contracts.SHA256([]byte("edited notes"))
		refuse(modified, providerconfig.ErrDenied)
		modified = approval
		modified.Publication.Build.SBOMSHA256 = contracts.SHA256([]byte("edited inventory"))
		refuse(modified, providerconfig.ErrDenied)
		modified = approval
		modified.Publication.Build.Attempt++
		refuse(modified, providerconfig.ErrDenied)
		for range 2 {
			if err := providerconfig.RecordPublicationApproval(t.Context(), dir, approval, now); err != nil {
				t.Fatal(err)
			}
		}
		refuse(makeApproval("v0.1.0-alpha.2", publisherPrivate), providerconfig.ErrConflict)
		read, err := providerconfig.ReadPublicationApproval(dir, settings, proposal)
		if err != nil || read == nil || read.ReleasePublicationApproval != approval || !read.RecordedAt.Equal(clock) {
			t.Fatalf("the next reader did not recover the original signed approval: %v, %v", read, err)
		}
		approvalDigest, err := contracts.Digest(read)
		if err != nil {
			t.Fatal(err)
		}
		draft := github.PreviewDraftPlan{SchemaVersion: contracts.Version, Scope: scope, Settings: settings.Revision,
			Repository: repo, Revision: proposal.Revision, Tag: approval.Publication.Tag, NotesSHA256: notes,
			Approval: approvalDigest, Installation: build.Installation, BotID: 10}
		if at, fresh, err := providerconfig.PreviewDraftReservation(t.Context(), dir, draft, false, now); err != nil || !at.IsZero() || fresh {
			t.Fatalf("preview created a staging reservation: %v, %t, %v", at, fresh, err)
		}
		at, fresh, err := providerconfig.PreviewDraftReservation(t.Context(), dir, draft, true, now)
		if err != nil || !fresh || !at.Equal(clock) {
			t.Fatalf("draft staging did not reserve the approval: %v, %t, %v", at, fresh, err)
		}
		clock = clock.Add(time.Minute)
		if after, fresh, err := providerconfig.PreviewDraftReservation(t.Context(), dir, draft, true, now); err != nil || fresh || !after.Equal(at) {
			t.Fatalf("staging retry replaced the first reservation: %v, %t, %v", after, fresh, err)
		}
		const stagedReleaseID = 75
		if err := providerconfig.RetainStagedPreviewDraft(t.Context(), dir, draft, stagedReleaseID, now); err != nil {
			t.Fatal(err)
		}
		if err := providerconfig.RetainStagedPreviewDraft(t.Context(), dir, draft, stagedReleaseID+1, now); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatalf("a different release ID replaced the original draft: %v", err)
		}
		asset, stagedAt, err := providerconfig.PlanPreviewAsset(dir, scope, settings.Revision, "archive", stagedReleaseID, clock)
		if err != nil || asset.SHA256 != archive.ArchiveSHA256 || !stagedAt.Equal(at) {
			t.Fatalf("signed archive did not resolve to the pinned draft: %+v %v", asset, err)
		}
		alteredAsset := asset
		alteredAsset.SHA256 = contracts.SHA256([]byte("unapproved archive"))
		if _, _, err := providerconfig.PreviewAssetReservation(t.Context(), dir, alteredAsset, true, now); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatalf("a different asset acquired upload authority: %v", err)
		}
		for _, want := range []bool{true, false} {
			if when, fresh, err := providerconfig.PreviewAssetReservation(t.Context(), dir, asset, true, now); err != nil ||
				fresh != want || !when.Equal(clock) {
				t.Fatalf("archive reservation is not durable: %v, %t, %v", when, fresh, err)
			}
		}
		promotion := func() (github.PreviewPromotionPlan, error) {
			return providerconfig.PlanPreviewPromotion(t.Context(), dir, scope, settings.Revision, stagedReleaseID, now)
		}
		if _, err := promotion(); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatalf("unobserved uploads allowed promotion planning: %v", err)
		}
		for i, role := range [...]string{"archive", "checksum", "sbom"} {
			plan, _, err := providerconfig.PlanPreviewAsset(dir, scope, settings.Revision, role, stagedReleaseID, clock)
			if err != nil {
				t.Fatal(err)
			}
			observed := github.PreviewAssetObservation{State: "asset_observed", ReleaseID: stagedReleaseID,
				Name: plan.Name, App: &github.AppScopeObservation{State: "verified"},
				Asset: &github.PublishedReleaseAsset{ID: uint64(100 + i), Name: plan.Name, SHA256: plan.SHA256}}
			if i != 0 {
				if err := providerconfig.RetainPreviewAsset(t.Context(), dir, plan, observed, now); !errors.Is(err, providerconfig.ErrConflict) {
					t.Fatalf("readback without a reservation was accepted: %v", err)
				}
				if _, fresh, err := providerconfig.PreviewAssetReservation(t.Context(), dir, plan, true, now); err != nil || !fresh {
					t.Fatalf("asset reservation failed: %t, %v", fresh, err)
				}
			}
			for range 2 {
				if err := providerconfig.RetainPreviewAsset(t.Context(), dir, plan, observed, now); err != nil {
					t.Fatal(err)
				}
			}
			observed.Asset.ID += 100
			if err := providerconfig.RetainPreviewAsset(t.Context(), dir, plan, observed, now); !errors.Is(err, providerconfig.ErrConflict) {
				t.Fatalf("replaced the original uploaded asset ID: %v", err)
			}
		}
		promotionPlan, err := promotion()
		if err != nil || promotionPlan.Build != archive || promotionPlan.Draft != draft || promotionPlan.ReleaseID != stagedReleaseID ||
			promotionPlan.Assets[0].ID != 100 || promotionPlan.Assets[1].ID != 101 || promotionPlan.Assets[2].ID != 102 {
			t.Fatalf("promotion did not pin the signed build and exact uploads: %+v %v", promotionPlan, err)
		}

		if when, fresh, err := providerconfig.PreviewPromotionReservation(t.Context(), dir, promotionPlan, false, now); err != nil ||
			fresh || !when.IsZero() {
			t.Fatalf("read-only planning took a publication reservation: %v %t %v", when, fresh, err)
		}
		altered := promotionPlan
		altered.Assets[0].ID += 50
		if _, _, err := providerconfig.PreviewPromotionReservation(t.Context(), dir, altered, true, now); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatalf("promotion accepted a substituted asset ID: %v", err)
		}
		reservedAt := clock
		for _, want := range []bool{true, false} {
			when, fresh, err := providerconfig.PreviewPromotionReservation(t.Context(), dir, promotionPlan, true, now)
			if err != nil || fresh != want || !when.Equal(reservedAt) {
				t.Fatalf("publication reservation is not durable: %v %t %v", when, fresh, err)
			}
			clock = clock.Add(time.Second)
		}

		draft.BotID++
		if _, _, err := providerconfig.PreviewDraftReservation(t.Context(), dir, draft, true, now); !errors.Is(err, providerconfig.ErrConflict) {
			t.Fatalf("another App bot inherited an existing reservation: %v", err)
		}
		clock = cutoff.AddDate(0, 0, 7)
		refuse(approval, providerconfig.ErrDenied)
		clock = cutoff.Add(2 * time.Minute)
	})

	clock = cutoff.AddDate(0, 0, 7)
	if _, err := selectWith(signature); !errors.Is(err, providerconfig.ErrDenied) {
		t.Fatalf("old window should not accept a selection: %v", err)
	}
	clock = cutoff.Add(time.Minute)
	if _, err := providerconfig.Save(t.Context(), dir, settings.Revision, config); err != nil {
		t.Fatal(err)
	}
	if _, err := selectWith(signature); !errors.Is(err, providerconfig.ErrConflict) {
		t.Fatalf("old settings revision should not accept a selection: %v", err)
	}
}
