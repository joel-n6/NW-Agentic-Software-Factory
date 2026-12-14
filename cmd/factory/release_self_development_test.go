package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestSelfDevelopmentEvidenceRequiresConsistentProtectedMerge(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
	}{
		{"observed", ""},
		{"solo", ""},
		{"solo-missing-check", "exact_premerge_ai_reviews_unconfirmed"},
		{"solo-no-human", "independent_human_approval_unconfirmed"},
		{"wrong-tip", "protected_merge_tip_or_review_policy_unconfirmed"},
		{"wrong-pinned-reviewer", "protected_merge_tip_or_review_policy_unconfirmed"},
		{"bypass-unchecked", "protected_merge_tip_or_review_policy_unconfirmed"},
		{"other-author", "independent_human_approval_unconfirmed"},
		{"approval-after-merge", "independent_human_approval_unconfirmed"},
		{"wrong-check-head", "exact_premerge_ai_reviews_unconfirmed"},
		{"wrong-bundle", "reviewed_bundle_identity_changed"},
		{"changed-reviewer-access", "merge_policy_changed_during_readback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mergedAt := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
			owner := github.MergeOwnerReadback{VerifyBypass: true, Reviewer: "reviewer", ReviewerID: 41, Contributor: "contributor"}
			target := github.HumanMergeTarget{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 405},
				Branch: "main", Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "tasks"},
				Settings: contracts.SHA256([]byte("saved")), PullID: 740, PullNumber: 33,
				Head: strings.Repeat("b", 64), Merge: strings.Repeat("c", 64)}
			bundle := candidate.ReviewedMerge{Base: strings.Repeat("a", 64), Candidate: target.Head, Merge: target.Merge,
				BundleSHA256: contracts.SHA256([]byte("bundle")), Strategy: "squash"}
			profiles := contracts.ReviewProfiles{
				Code: contracts.ReviewCheck{AppID: 403, Name: "code"}, Security: contracts.ReviewCheck{AppID: 404, Name: "security"},
			}
			if strings.HasPrefix(tc.name, "solo") {
				profiles.Solo = true
				profiles.Security.AppID = profiles.Code.AppID
			}
			var calls []string
			readers := selfDevelopmentReaders{
				protection: func(_ context.Context, repo contracts.PublicGitHubRepository, branch, strategy string,
					pins contracts.ReviewProfiles, requested github.MergeOwnerReadback,
				) (github.MergeProtectionObservation, error) {
					calls = append(calls, "protection")
					if repo != target.Repository || branch != target.Branch || strategy != bundle.Strategy || pins != profiles || requested != owner {
						t.Fatal("branch lookup received different settings or authority")
					}
					out := github.MergeProtectionObservation{State: "rules_observed", Repository: repo, Branch: branch, Revision: target.Merge,
						RequiredApprovals: 1, PinnedCodeReview: true, PinnedSecurity: true, RulesetIDs: []uint64{3},
						BypassVerification: "no_bypass_actors_observed",
						Reviewer: &github.MergeReviewerObservation{State: "eligible_account_observed", Reviewer: owner.Reviewer,
							Contributor: owner.Contributor, ReviewerID: 41, ContributorID: 42, Permission: "write"}}
					if profiles.Solo {
						out.PinnedPolicy = true
						out.RequiredApprovals = 0
					}
					switch tc.name {
					case "wrong-tip":
						out.Revision = target.Head
					case "wrong-pinned-reviewer":
						out.Reviewer.ReviewerID++
					case "bypass-unchecked":
						out.BypassVerification = "owner_readback_required"
					case "changed-reviewer-access":
						if len(calls) > 1 {
							out.Reviewer.Permission = "read"
							out.Reviewer.State = "reviewer_permission_ineligible"
						}
					}
					return out, nil
				},
				human: func(_ context.Context, got github.HumanMergeTarget, verify bool) (github.HumanMergeObservation, error) {
					calls = append(calls, "human")
					want := target
					want.ReviewerID = 41
					if got != want || !verify {
						t.Fatal("merged PR lookup received different settings or reviewer identity")
					}
					out := github.HumanMergeObservation{Target: got, State: "approval_observed", AuthorID: 42, MergedByID: 44,
						MergedAt: &mergedAt, Approval: &github.Review{ID: 72, ReviewerID: 41, CommitSHA: got.Head,
							State: "APPROVED", SubmittedAt: mergedAt.Add(-time.Second)}}
					if tc.name == "solo-no-human" {
						out.Approval = nil
					}
					if tc.name == "other-author" {
						out.AuthorID = 43
					}
					if tc.name == "approval-after-merge" {
						out.Approval.SubmittedAt = mergedAt.Add(time.Second)
					}
					return out, nil
				},
				ai: func(_ context.Context, got contracts.MergedReviewTarget) (github.ReviewGateReport, error) {
					calls = append(calls, "ai")
					if !got.MergedAt.Equal(mergedAt) || got.HeadSHA != target.Head || got.Revision != target.Merge {
						t.Fatal("the AI review readback was not bound to the observed merge")
					}
					completed := mergedAt.Add(-time.Second)
					check := func(id uint64, pin contracts.ReviewCheck) github.ReviewGateResult {
						return github.ReviewGateResult{State: "check_succeeded", Expected: pin,
							Check: &github.Check{ID: id, AppID: pin.AppID, Name: pin.Name, HeadSHA: target.Head,
								Status: "completed", Conclusion: "success", CompletedAt: &completed}}
					}
					out := github.ReviewGateReport{State: "reviews_passed", Scope: target.Scope, RepositoryID: target.Repository.ID,
						PullID: target.PullID, PullNumber: target.PullNumber, HeadSHA: target.Head, IntegrationSHA: target.Merge,
						Code: check(34, profiles.Code), Security: check(35, profiles.Security)}
					if profiles.Solo && tc.name != "solo-missing-check" {
						policyCheck := check(36, contracts.ReviewCheck{AppID: profiles.Code.AppID, Name: contracts.SoloCheckName})
						out.SoloPolicy = &policyCheck
					}
					if tc.name == "wrong-check-head" {
						out.Security.Check.HeadSHA = bundle.Base
					}
					return out, nil
				},
				bundle: func(_ context.Context, got candidate.ReviewedMerge) (candidate.ReviewedMergeProof, error) {
					calls = append(calls, "bundle")
					if got != bundle {
						t.Fatal("bundle verification received different identities")
					}
					out := candidate.ReviewedMergeProof{SchemaVersion: contracts.Version, Base: bundle.Base,
						Candidate: target.Head, Merge: target.Merge, Strategy: "squash", Tree: strings.Repeat("d", 64),
						BundleSHA256: bundle.BundleSHA256}
					if tc.name == "wrong-bundle" {
						out.Merge = target.Head
					}
					return out, nil
				},
			}
			out, err := observeSelfDevelopment(t.Context(), target, owner, bundle, profiles, readers)
			if err != nil || out.Reason != tc.reason {
				t.Fatalf("unexpected evidence: %+v %v", out, err)
			}
			if tc.reason == "" {
				if out.State != "merge_evidence_observed" || out.Bundle == nil || out.Reviews == nil || out.HumanMerge == nil ||
					strings.Join(calls, ",") != "protection,human,ai,bundle,protection" {
					t.Fatalf("the complete evidence was not observed: %+v %v", out, calls)
				}
			} else if out.State != "hold" {
				t.Fatalf("unproven merge passed: %+v", out)
			}
		})
	}
}
