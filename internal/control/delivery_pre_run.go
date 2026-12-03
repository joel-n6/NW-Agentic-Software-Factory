package control

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// DeliveryPreRun projects the enrolled delivery controls and optional owner
// status. It grants no authority and makes no claim of a live runner or balance.
type DeliveryPreRun struct {
	SchemaVersion  int               `json:"schema_version"`
	Scope          contracts.Scope   `json:"scope"`
	TaskID         string            `json:"task_id"`
	BaseRevision   string            `json:"base_revision"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	State          string            `json:"state"`
	Stage          string            `json:"stage,omitempty"`
	Run            *contracts.RunRef `json:"run,omitempty"`
	Attempt        int               `json:"attempt,omitempty"`
	LaunchDeadline *time.Time        `json:"launch_deadline,omitempty"`
	Builder        PreRunBuilder     `json:"builder"`
	Spend          PreRunSpend       `json:"spend"`
	RequiredChecks []PreRunCheck     `json:"required_local_checks"`
	ExternalChecks string            `json:"external_checks"`
	AllowedEffects PreRunEffects     `json:"allowed_effects"`
	NextDecision   string            `json:"next_human_decision"`
}

type PreRunBuilder struct {
	Harness        string `json:"harness"`
	HarnessVersion string `json:"harness_version"`
	Model          string `json:"model"`
	Route          string `json:"route"`
	ProfileSHA256  string `json:"profile_sha256"`
	RequestSHA256  string `json:"request_sha256,omitempty"`
	Source         string `json:"source"`
}

type PreRunSpend struct {
	State          string     `json:"state"`
	OneCallCeiling *int64     `json:"one_call_ceiling_micro_usd,omitempty"`
	QuoteSHA256    string     `json:"quote_sha256,omitempty"`
	QuoteExpiresAt *time.Time `json:"quote_expires_at,omitempty"`
	Balance        string     `json:"available_balance"`
	Authorization  string     `json:"dispatch_authorization"`
}

type PreRunCheck struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256,omitempty"`
}

type PreRunEffects struct {
	CandidateFile   string `json:"candidate_file"`
	CandidateWrite  string `json:"candidate_write"`
	SourceWrite     string `json:"source_checkout_write"`
	GitHubWrite     string `json:"github_write"`
	TaskSourceWrite string `json:"task_source_write"`
}

// InspectDeliveryPreRun reads a bounded projection of the exact enrolled
// delivery, optionally joined to status returned by the enrolled owner socket.
// A spend enrollment passed here has already been loaded and digest-pinned by
// the caller. The view never contacts a runner or reads a spend ledger.
func InspectDeliveryPreRun(ctx context.Context, e contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest,
	status *contracts.Admission, prepared *DeliveryPlanPreparation, budget *spend.PendingEnrollment) (DeliveryPreRun, error) {
	now := time.Now().UTC()
	if !m.DeliverCandidate || e.Delivery == nil {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "pre-run requires an enrolled candidate delivery")
	}
	if err := m.Validate(e, now); err != nil {
		return DeliveryPreRun{}, err
	}
	if _, err := cfg.bind(e); err != nil {
		return DeliveryPreRun{}, err
	}
	requestSHA, err := contracts.Digest(m)
	if err != nil {
		return DeliveryPreRun{}, err
	}
	file, check := contracts.CheckFixturePath, PreRunCheck{Name: "Isolated Python clamp behavior", SHA256: lima.CandidateCheckSHA256()}
	model, route := contracts.CodexSmokeModel, "reviewed-clamp-responses"
	if cfg.Task != nil {
		file, check = cfg.Task.File, PreRunCheck{Name: "Isolated Python CLI behavior", SHA256: cfg.Task.CheckSHA256}
		model = (contracts.PublicTaskInput{Model: cfg.Native.PublicTaskModel}).EffectiveModel()
		route = "synthetic-public-file-responses"
		if cfg.Native.FundedPublicTaskGateway {
			route = "funded-public-file-responses"
		}
	}
	out := DeliveryPreRun{
		SchemaVersion: contracts.Version, Scope: e.Scope, TaskID: m.TaskID, BaseRevision: e.BaseRevision, ManifestSHA256: requestSHA,
		State: "admission_not_observed", NextDecision: "review_manifest_before_submission",
		Builder: PreRunBuilder{Harness: "codex", HarnessVersion: contracts.CodexSmokeVersion, Model: model, Route: route,
			ProfileSHA256: cfg.Native.NativeProfileSHA256, Source: "enrolled_profile"},
		Spend:          PreRunSpend{State: "quote_unavailable", Balance: "not_inspected", Authorization: "not_inspected"},
		RequiredChecks: []PreRunCheck{check, {Name: "Exact Git candidate and bundle verification"}, {Name: "Owner approval on the exact candidate"}},
		ExternalChecks: "not_inspected",
		AllowedEffects: PreRunEffects{CandidateFile: file, CandidateWrite: "private_snapshot_only", SourceWrite: "denied",
			GitHubWrite: "separate_publication_approval", TaskSourceWrite: "denied"},
	}
	if status == nil {
		if prepared != nil || budget != nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "prepared inputs require owner status for the exact builder")
		}
		return out, nil
	}
	if status.Scope != e.Scope || status.EpochID != e.EpochID || status.RequestDigest != requestSHA || status.Run.WorkflowID != m.WorkflowID() ||
		status.Run.RunID == "" || status.TaskID != m.TaskID || status.SubmissionID != m.SubmissionID {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "owner status differs from the reviewed manifest and enrollment")
	}
	out.Run, out.State, out.NextDecision = &status.Run, status.State, "inspect_current_owner_status"
	progress := status.Delivery
	if progress == nil {
		if prepared != nil || budget != nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "no exact builder launch is available for the supplied spend enrollment")
		}
		return out, nil
	}
	in := contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: requestSHA}
	if err := progress.Validate(in, status.Run); err != nil {
		return DeliveryPreRun{}, err
	}
	call := progress.Call
	out.Attempt, out.Stage = call.Attempt, call.Stage
	if call.Stage != contracts.DeliveryBuild || progress.CancellationRequested ||
		(status.State != contracts.DeliveryWaitingPlan && status.State != "RUNNING") || status.State != progress.State || !now.Before(call.Deadline) {
		if prepared != nil || budget != nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "no active builder launch matches the supplied spend enrollment")
		}
		return out, nil
	}
	out.LaunchDeadline = &call.Deadline
	native := clampNative{config: cfg.Native, target: cfg.NativeTarget, plans: cfg.PlansRoot, task: cfg.Task}
	ref := deliveryLaunch(call, "builder")
	plan, err := native.readPlan(ctx, call, ref, false)
	var request *contracts.LaunchRequest
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if status.State == contracts.DeliveryWaitingPlan {
			out.NextDecision = "review_exact_launch_plan"
		}
	case err != nil:
		return DeliveryPreRun{}, err
	default:
		out.NextDecision = "inspect_dispatch_state_before_any_new_approval"
		out.Builder.Source = "stored_plan"
		request = &plan.Request
	}
	if prepared != nil {
		preview, err := validatePreRunPreparation(native, call, ref, *prepared)
		if err != nil {
			return DeliveryPreRun{}, err
		}
		if request == nil && status.State == contracts.DeliveryWaitingPlan {
			request = &preview
			out.Builder.Source = "prepared_request"
			out.NextDecision = "review_exact_launch_grant"
		} else {
			previewSHA, _ := contracts.Digest(preview)
			if planSHA, _ := contracts.Digest(request); request == nil || previewSHA != planSHA {
				return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "prepared input differs from the current stored plan")
			}
		}
	}
	if request != nil {
		out.Builder.RequestSHA256, _ = contracts.Digest(*request)
	}
	if budget != nil {
		if request == nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "cannot bind the spend quote without the exact prepared request or stored plan")
		}
		out.Spend, err = preRunSpend(out.Spend, *budget, cfg, *request, now)
		if err != nil {
			return DeliveryPreRun{}, err
		}
	}
	return out, nil
}

// LoadDeliveryPreparation reads the private output of prepare-attempt.
func LoadDeliveryPreparation(path string) (DeliveryPlanPreparation, error) {
	var prepared DeliveryPlanPreparation
	err := readPrivatePlan(filepath.Dir(path), filepath.Base(path), &prepared)
	return prepared, err
}

func validatePreRunPreparation(native clampNative, call contracts.DeliveryCall, ref contracts.LaunchRef, prepared DeliveryPlanPreparation) (contracts.LaunchRequest, error) {
	request := prepared.Request
	if prepared.PlanWritten || request.PublicTask == nil {
		return request, contracts.Reject(contracts.CodeConflict, "preview requires public-file prepare-attempt output without a grant")
	}
	draft := ClampNativePlan{SchemaVersion: contracts.Version, Call: prepared.Call, Request: request,
		PromptSHA256: contracts.SHA256([]byte(request.PublicTask.Prompt())), BaseSHA256: request.PublicTask.Task.PreimageSHA256}
	return request, native.validatePlan(call, ref, draft)
}

func preRunSpend(out PreRunSpend, budget spend.PendingEnrollment, cfg ClampDeliveryConfig, request contracts.LaunchRequest, now time.Time) (PreRunSpend, error) {
	digest, err := contracts.Digest(request)
	terms := budget.Terms
	if err != nil || terms.Launch != request.Ref || terms.Model != request.NativeModel() ||
		budget.Worker.JournalSHA256 != cfg.NativeTarget.JournalID || budget.Worker.StateRoot != cfg.Native.StateRoot ||
		budget.Worker.RequestSHA256 != digest || terms.ExpiresAt.After(request.Deadline) {
		return PreRunSpend{}, contracts.Reject(contracts.CodeConflict, "spend quote differs from the admitted builder, request or journal")
	}
	if request.PublicTask != nil {
		binding, err := request.PublicTask.Binding()
		projection := budget.PublicTask
		if budget.FundedPublicTask != nil {
			projection = &budget.FundedPublicTask.Projection
		}
		if err != nil || projection == nil || projection.Binding != binding ||
			binding.FundedPublicTask != (budget.FundedPublicTask != nil) {
			return PreRunSpend{}, contracts.Reject(contracts.CodeConflict, "spend quote differs from the reviewed task projection")
		}
	} else if budget.PublicTask != nil || budget.FundedPublicTask != nil {
		return PreRunSpend{}, contracts.Reject(contracts.CodeConflict, "public-task spend quote cannot be used for the clamp")
	}
	if budget.Quote == nil {
		return out, nil
	}
	out.State, out.QuoteSHA256, out.QuoteExpiresAt = "reviewed_one_call_quote", terms.PricingBasisSHA256, &terms.ExpiresAt
	if now.Before(terms.NotBefore) || !now.Before(terms.ExpiresAt) {
		out.State = "quote_outside_window"
		return out, nil
	}
	if budget.PreviewOnly {
		out.State = "preview_only_quote"
	}
	out.OneCallCeiling = &terms.WorstCaseMicroUSD
	return out, nil
}
