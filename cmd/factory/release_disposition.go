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
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/reviewevidence"
)

func releaseDisposition(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	pull := flags.String("pull", "", "Independently reviewed exact PR identity JSON")
	var target reviewevidence.LocalReviewTarget
	flags.StringVar(&target.Settings, "revision", "", "Expected settings revision")
	flags.StringVar(&target.AcceptanceDirectory, "acceptance-artifacts", "", "Private independent acceptance capture for maintainer PRs")
	flags.StringVar(&target.CodeDirectory, "code-artifacts", "", "Private Codex CLI capture directory")
	flags.StringVar(&target.SecurityDirectory, "security-artifacts", "", "Private Codex Security scan directory")
	reads := reviewReadFlags(flags)
	hosted := flags.Bool("hosted-security", false, "Read the live GitHub Codex Security receipt for this exact pull")
	inspect := operation == "inspect-hosted-security"
	var input string
	var role, approvedPlan, installation string
	if operation == "prepare-disposition" {
		flags.StringVar(&input, "input", "", "Reviewed disposition input JSON")
	} else if !inspect {
		flags.StringVar(&input, "decision-dir", "", "Private directory with the signed disposition")
	}
	if operation == "publish-review-check" {
		flags.StringVar(&role, "role", "", "One authorized public check: code, security or policy")
		flags.StringVar(&approvedPlan, "plan-sha256", "", "Digest of the reviewed check plan")
		flags.StringVar(&installation, "installation", "", "Reviewed dedicated GitHub App installation pins; read its JWT from stdin")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || *pull == "" || (!inspect && input == "") || !contracts.IsDigest(target.Settings) {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the settings revision, PR identity and review evidence paths")
	}
	if err := jsoninput.Load(*pull, &target.Pull); err != nil {
		return nil, err
	}
	snapshot, err := providerconfig.Load(*settings)
	if err != nil {
		return nil, err
	}
	if snapshot.Revision != target.Settings {
		return nil, providerconfig.ErrConflict
	}
	policy, err := snapshot.ReleasePolicy(target.Pull.Scope)
	if err != nil || policy.GitHub == nil || policy.LocalReviews == nil {
		return nil, providerconfig.ErrDenied
	}
	target.Repository, target.Authority = *policy.GitHub, *policy.LocalReviews

	ctx, cleanup, err := reads.open(ctx, target.Repository)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	solo := policy.Reviews != nil && policy.Reviews.Solo
	if solo && (operation == "verify-disposition" || operation == "retain-disposition") {
		// Historical verification checks the signed route and its captures.
		// Live author and approval checks remain mandatory for every publication.
		target.RequireAcceptance = target.AcceptanceDirectory != ""
	} else if solo && !inspect {
		target.RequireAcceptance, err = github.SoloMaintainerPull(ctx, target.Repository, policy.Branch, target.Pull, *policy.IndependentReviewer, policy.SoloHoldPaths)
		if err != nil {
			return nil, err
		}
	}
	if inspect || *hosted {
		if target.SecurityDirectory != "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "choose one security evidence source")
		}
		h, err := github.ReadHostedSecurity(ctx, target.Repository, policy.Branch, target.Pull)
		if err != nil {
			return nil, err
		}
		if inspect {
			return h, nil
		}
		target.Hosted = &h
	}
	var result any
	switch operation {
	case "prepare-disposition":
		var disposition reviewevidence.DispositionInput
		if err := jsoninput.Load(input, &disposition); err != nil {
			return nil, err
		}
		if target.Hosted != nil {
			if disposition.Security.Version != "" || disposition.Security.Hosted != nil || disposition.Security.ManifestSHA256 != "" {
				return nil, contracts.Reject(contracts.CodeInvalid, "supply only a decision and notes for live hosted evidence")
			}
			disposition.Security.Version = "codex-connector-v1"
			disposition.Security.Hosted = target.Hosted
		}
		result, err = reviewevidence.PrepareDisposition(target, disposition, time.Now())
	case "verify-disposition", "retain-disposition":
		result, err = reviewevidence.VerifyDisposition(target, input, time.Now())
	case "merge-review-gate", "plan-review-checks", "publish-review-check":
		if policy.Reviews == nil {
			return nil, contracts.Reject(contracts.CodeInvalid, "review gate and check preview require configured code and security check producer pins")
		}
		var preview github.ReviewCheckPlan
		var approval *github.Review
		var confirmApproval func(context.Context) error
		if (operation == "merge-review-gate" || solo) && policy.IndependentReviewer != nil {
			if solo && target.RequireAcceptance {
				confirmApproval = func(ctx context.Context) error {
					same, err := github.SoloMaintainerPull(ctx, target.Repository, policy.Branch, target.Pull, *policy.IndependentReviewer, policy.SoloHoldPaths)
					if err != nil {
						return err
					}
					if !same {
						return contracts.Reject(contracts.CodeConflict, "Solo review route changed")
					}
					return nil
				}
			} else {
				confirmApproval = func(ctx context.Context) error {
					observed, err := github.ConfirmOpenReviewApproval(ctx, target.Repository, policy.Branch, target.Pull, *policy.IndependentReviewer)
					if err != nil {
						return err
					}
					approval = &observed
					return nil
				}
			}
		}
		result, err = checkOpenDisposition(ctx,
			operation == "merge-review-gate",
			func(ctx context.Context) error {
				return github.ConfirmOpenReviewPull(ctx, target.Repository, policy.Branch, policy.Strategy, target.Pull)
			},
			func() (reviewevidence.VerifiedLocalReview, error) {
				verified, err := reviewevidence.VerifyDisposition(target, input, time.Now())
				if err != nil {
					return verified, err
				}
				digest, err := contracts.Digest(verified.Statement)
				if err != nil {
					return verified, err
				}
				if operation == "merge-review-gate" {
					if verified.State != "both_reviews_accepted" {
						return verified, nil
					}
					// Read check runs before the final human approval and ref confirmations.
					report, readErr := github.ObserveOpenReviews(ctx, target.Pull.Scope, target.Repository,
						policy.Branch, target.Pull.PullNumber, *policy.Reviews, policy.Strategy)
					if readErr != nil {
						return verified, readErr
					}
					if !report.MatchesDisposition(target.Pull, digest) {
						return verified, contracts.Reject(contracts.CodeConflict, "hold merge: both current reviews and GitHub requirements must match the signed PR")
					}
					return verified, nil
				}
				decision := verified.Statement.Input
				preview, err = github.PreviewReviewChecks(ctx, target.Repository, target.Pull, policy.Branch, *policy.Reviews,
					digest, decision.Code.Disposition.Outcome, decision.Security.Disposition.Outcome)
				return verified, err
			}, confirmApproval)
		if err == nil && approval != nil {
			result = struct {
				reviewevidence.VerifiedLocalReview
				IndependentApproval *github.Review `json:"independent_approval"`
			}{VerifiedLocalReview: result.(reviewevidence.VerifiedLocalReview), IndependentApproval: approval}
		}
		if operation != "merge-review-gate" {
			result = preview
		}
	}
	if err != nil {
		return nil, err
	}
	snapshot, err = providerconfig.Load(*settings)
	if err != nil {
		return nil, err
	}
	if snapshot.Revision != target.Settings {
		return nil, providerconfig.ErrConflict
	}
	if operation == "retain-disposition" {
		return result, providerconfig.RetainLocalReview(ctx, *settings, result.(reviewevidence.VerifiedLocalReview), time.Now())
	}
	if operation == "plan-review-checks" || operation == "publish-review-check" {
		plan := result.(github.ReviewCheckPlan)
		measured, err := contracts.Digest(plan)
		if err != nil {
			return nil, err
		}
		if operation == "plan-review-checks" {
			return struct {
				Plan   github.ReviewCheckPlan `json:"plan"`
				SHA256 string                 `json:"plan_sha256"`
			}{Plan: plan, SHA256: measured}, nil
		}
		if measured != approvedPlan || (role != "code" && role != "security" && !(role == "policy" && solo && plan.Policy != nil)) {
			return nil, contracts.Reject(contracts.CodeConflict, "publication requires the exact approved plan and one check role")
		}
		var pin github.AppInstallationTarget
		if err := jsoninput.Load(installation, &pin); err != nil {
			return nil, err
		}
		check := plan.Code
		if role == "security" {
			check = plan.Security
		}
		if role == "policy" {
			check = *plan.Policy
		}
		intent := providerconfig.ReviewCheckReservation{Scope: target.Pull.Scope, Repository: plan.Repository.ID,
			Head: target.Pull.Head, AppID: check.Producer.AppID, Context: check.Producer.Name,
			Settings: target.Settings, Plan: approvedPlan}
		return github.PublishReviewCheck(ctx, plan, role, policy.Strategy, pin, os.Stdin, func(ctx context.Context) (bool, error) {
			return providerconfig.ReserveReviewCheck(ctx, *settings, intent)
		})
	}
	return result, nil
}

func checkOpenDisposition(ctx context.Context, requireAcceptance bool, confirm func(context.Context) error,
	verify func() (reviewevidence.VerifiedLocalReview, error), confirmApproval func(context.Context) error,
) (reviewevidence.VerifiedLocalReview, error) {
	var empty reviewevidence.VerifiedLocalReview
	if err := confirm(ctx); err != nil {
		return empty, err
	}
	out, err := verify()
	if err != nil {
		return empty, err
	}
	if requireAcceptance && out.State != "both_reviews_accepted" {
		return empty, contracts.Reject(contracts.CodeConflict, "the two signed local reviews have not both been accepted")
	}
	if confirmApproval != nil {
		if err := confirmApproval(ctx); err != nil {
			return empty, err
		}
	}
	if err := confirm(ctx); err != nil {
		return empty, err
	}
	return out, nil
}

type reviewReads struct{ path, digest string }

func reviewReadFlags(flags *flag.FlagSet) *reviewReads {
	r := new(reviewReads)
	flags.StringVar(&r.path, "read-gh", "", "Absolute reviewed native gh executable for signed-in public reads")
	flags.StringVar(&r.digest, "read-gh-sha256", "", "Independently reviewed gh SHA-256")
	return r
}

func (r reviewReads) open(ctx context.Context, repo contracts.PublicGitHubRepository) (context.Context, func(), error) {
	if r.path == "" && r.digest == "" {
		return ctx, func() {}, nil
	}
	return github.WithReviewCLI(ctx, repo, r.path, r.digest)
}
