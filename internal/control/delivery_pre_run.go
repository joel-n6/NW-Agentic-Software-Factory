package control

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// DeliveryPreRun projects the enrolled delivery controls and optional owner
// status. It grants no authority and makes no claim of a live runner or balance.
type DeliveryPreRun struct {
	Criteria          *CriteriaReport   `json:"criteria,omitempty"`
	SchemaVersion     int               `json:"schema_version"`
	Scope             contracts.Scope   `json:"scope"`
	TaskID            string            `json:"task_id"`
	BaseRevision      string            `json:"base_revision"`
	ManifestSHA256    string            `json:"manifest_sha256"`
	State             string            `json:"state"`
	Stage             string            `json:"stage,omitempty"`
	Run               *contracts.RunRef `json:"run,omitempty"`
	Attempt           int               `json:"attempt,omitempty"`
	LaunchDeadline    *time.Time        `json:"launch_deadline,omitempty"`
	Builder           PreRunBuilder     `json:"builder"`
	Spend             PreRunSpend       `json:"spend"`
	RequiredChecks    []PreRunCheck     `json:"required_local_checks"`
	ExternalChecks    string            `json:"external_checks"`
	DispatchReadiness string            `json:"dispatch_readiness"`
	AllowedEffects    PreRunEffects     `json:"allowed_effects"`
	NextDecision      string            `json:"next_human_decision"`
}

type PreRunBuilder struct {
	Harness         string `json:"harness"`
	HarnessVersion  string `json:"harness_version"`
	Model           string `json:"model"`
	Route           string `json:"route"`
	ProfileSHA256   string `json:"profile_sha256"`
	RequestSHA256   string `json:"request_sha256,omitempty"`
	RequestEvidence string `json:"request_evidence"`
	StoredGrant     string `json:"stored_grant,omitempty"`
	Source          string `json:"source"`
}

type PreRunSpend struct {
	State          string     `json:"state"`
	OneCallCeiling *int64     `json:"one_call_ceiling_micro_usd,omitempty"`
	QuoteSHA256    string     `json:"quote_sha256,omitempty"`
	QuoteExpiresAt *time.Time `json:"quote_expires_at,omitempty"`
	TermsExpiresAt *time.Time `json:"terms_expires_at,omitempty"`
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

// PreRunInputs keeps optional preparation and spend evidence independent.
type PreRunInputs struct {
	Preparation            *DeliveryPlanPreparation
	PreparationUnavailable bool
	Spend                  *spend.PendingEnrollment
}

// InspectDeliveryPreRun reads a bounded projection of the exact enrolled
// delivery, optionally joined to status returned by the enrolled owner socket.
// It reads optional records only for a current builder waiting on a plan.
// Binding a record to the run does not check readiness to dispatch.
func InspectDeliveryPreRun(ctx context.Context, e contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest,
	status *contracts.Admission, readStatus func(context.Context) (contracts.Admission, error),
	loadInputs func() (PreRunInputs, error)) (DeliveryPreRun, error) {
	now := time.Now().UTC()
	if !m.DeliverCandidate || e.Delivery == nil {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "pre-run requires an enrolled candidate delivery")
	}
	validateAt := now
	if status != nil {
		validateAt = m.IssuedAt
	}
	if err := m.Validate(e, validateAt); err != nil {
		return DeliveryPreRun{}, err
	}
	if err := ctx.Err(); err != nil {
		return DeliveryPreRun{}, err
	}
	if err := cfg.checkSource(e); err != nil {
		return DeliveryPreRun{}, err
	}
	target, err := cfg.recordedTaskTarget()
	configSHA, configErr := contracts.Digest(cfg)
	target.ConfigSHA256 = configSHA
	if err != nil || configErr != nil || target != *e.Delivery {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "reviewed delivery config differs from enrollment")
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
	checks := []PreRunCheck{check, {Name: "Exact Git candidate and bundle verification"}}
	if m.RequireClarification {
		checks = append(checks, PreRunCheck{Name: "Owner clarification on the exact candidate"})
	}
	checks = append(checks, PreRunCheck{Name: "Owner approval on the exact candidate"})
	out := DeliveryPreRun{
		SchemaVersion: contracts.Version, Scope: e.Scope, TaskID: m.TaskID, BaseRevision: e.BaseRevision, ManifestSHA256: requestSHA,
		State: "admission_not_observed", NextDecision: "review_manifest_before_submission",
		Builder: PreRunBuilder{Harness: "codex", HarnessVersion: contracts.CodexSmokeVersion, Model: model, Route: route,
			ProfileSHA256: cfg.Native.NativeProfileSHA256, Source: "enrolled_profile", RequestEvidence: "not_inspected"},
		Spend:             PreRunSpend{State: "quote_unavailable", Balance: "not_inspected", Authorization: "not_inspected"},
		RequiredChecks:    checks,
		ExternalChecks:    "not_inspected",
		DispatchReadiness: "not_inspected",
		AllowedEffects: PreRunEffects{CandidateFile: file, CandidateWrite: "private_snapshot_only", SourceWrite: "denied",
			GitHubWrite: "separate_publication_approval", TaskSourceWrite: "denied"},
	}
	if status == nil {
		if loadInputs != nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeInvalid, "prepared inputs require owner status for the exact builder")
		}
		return out, nil
	}
	var original *contracts.RunRef
	if status.DraftRepair != nil {
		original = &status.DraftRepair.OriginalRun
	}
	if status.Scope != e.Scope || status.EpochID != e.EpochID || status.RequestDigest != requestSHA || !m.CheckChildRun(status.Run, original) ||
		status.Run.RunID == "" || status.TaskID != m.TaskID || status.SubmissionID != m.SubmissionID {
		return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "owner status differs from the reviewed manifest and enrollment")
	}
	out.Run, out.State, out.NextDecision = &status.Run, status.State, "inspect_current_owner_status"
	progress := status.Delivery
	if progress == nil {
		// Identity on a status without stage progress does not attest the
		// daemon's delivery configuration. Only project recorded run facts.
		out.Builder = PreRunBuilder{Harness: "unconfirmed", HarnessVersion: "unconfirmed", Model: "unconfirmed",
			Route: "unconfirmed", Source: "unconfirmed", RequestEvidence: "not_inspected"}
		out.RequiredChecks = []PreRunCheck{}
		out.AllowedEffects.CandidateFile = ""
		out.AllowedEffects.CandidateWrite = "unconfirmed"
		return out, nil
	}
	in := contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: requestSHA, DraftRepair: status.DraftRepair}
	if err := progress.Validate(in, status.Run); err != nil {
		return DeliveryPreRun{}, err
	}
	call := progress.Call
	out.Attempt, out.Stage = call.Attempt, call.Stage
	if call.Stage != contracts.DeliveryBuild || progress.CancellationRequested ||
		(status.State != contracts.DeliveryWaitingPlan && status.State != "RUNNING") || status.State != progress.State ||
		!preRunWindowOpen(now, e.ExpiresAt, call) {
		return out, nil
	}
	out.LaunchDeadline = &call.Deadline
	if status.State == "RUNNING" {
		// Owner status does not identify which request the running activity
		// consumed. A local plan copy cannot establish its identity.
		out.NextDecision = "inspect_dispatch_state_before_any_new_approval"
		out.Spend.State = "running_request_unconfirmed"
		return out, nil
	}
	out.NextDecision = "review_exact_launch_plan"
	out.Builder.RequestEvidence = "not_observed"
	var options PreRunInputs
	if loadInputs != nil {
		options, err = loadInputs()
		if err != nil {
			return DeliveryPreRun{}, err
		}
	}
	prepared, budget := options.Preparation, options.Spend
	native := clampNative{config: cfg.Native, target: cfg.NativeTarget, plans: cfg.PlansRoot, providerSettings: cfg.ProviderSettingsRoot, task: cfg.Task}
	ref := deliveryLaunch(call, "builder")
	plan, err := native.readPreRunPlan(call, ref)
	planExists, planUnreadable := err == nil, unreadablePlan(err)
	if err != nil && !DeliveryInputUnavailable(err) {
		return DeliveryPreRun{}, err
	}
	var request, preparedRequest *contracts.LaunchRequest
	if prepared != nil {
		preview, err := validatePreRunPreparation(native, call, ref, *prepared)
		if err != nil {
			return DeliveryPreRun{}, err
		}
		preparedRequest = &preview
		request = preparedRequest
		out.Builder.Source = "prepared_request"
		out.NextDecision = "review_saved_launch_request"
	}
	if planExists {
		if !matchesPreparedRequest(preparedRequest, plan.Request) {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "saved preparation differs from the current stored plan")
		}
		request = &plan.Request
		out.Builder.Source = "stored_plan"
		out.NextDecision = "inspect_dispatch_state_before_any_new_approval"
	}
	if budget != nil {
		if err := validatePreRunSpendScope(*budget, cfg, ref, model, call); err != nil {
			return DeliveryPreRun{}, err
		}
		if request != nil {
			if err := validatePreRunSpendBinding(*budget, *request); err != nil {
				return DeliveryPreRun{}, err
			}
		}
	}
	if readStatus != nil {
		// Offline verification may overlap an owner installing a plan or a
		// workflow transition. Repeat both observations once before advising.
		current, err := readStatus(ctx)
		if err != nil {
			return DeliveryPreRun{}, err
		}
		if !reflect.DeepEqual(*status, current) {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "owner status changed while reading pre-run evidence; refresh the preview")
		}
		latestPlan, err := native.readPreRunPlan(call, ref)
		if err != nil && !DeliveryInputUnavailable(err) {
			return DeliveryPreRun{}, err
		}
		if err == nil && !matchesPreparedRequest(preparedRequest, latestPlan.Request) {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "saved preparation differs from the latest stored plan")
		}
		if planUnreadable && err == nil {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "stored plan became readable; refresh the preview")
		}
		if planUnreadable || unreadablePlan(err) {
			planUnreadable, planExists = true, false
		} else if planExists != (err == nil) || (planExists && !reflect.DeepEqual(plan, latestPlan)) {
			return DeliveryPreRun{}, contracts.Reject(contracts.CodeConflict, "native plan changed while reading pre-run evidence; refresh the preview")
		}
	}
	if err := ctx.Err(); err != nil {
		return DeliveryPreRun{}, err
	}
	if budget != nil {
		if err := budget.VerifyReviewedRoute(); spend.PricingEvidenceUnavailable(err) {
			budget = nil
		} else if err != nil {
			return DeliveryPreRun{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return DeliveryPreRun{}, err
	}
	// The observations above are bounded reads. Launch and quote deadlines
	// still apply, and dispatch independently verifies the current authority.
	now = time.Now().UTC()
	if !out.launchWindowCurrent(now, e.ExpiresAt, call) {
		return out, nil
	}
	if planUnreadable {
		out.Builder.StoredGrant = "unconfirmed"
		out.NextDecision = "inspect_private_plan"
		request = preparedRequest
		if request == nil {
			out.Builder.Source = "enrolled_profile"
			out.Builder.RequestEvidence = "unconfirmed"
			return out, nil
		}
		out.Builder.Source = "prepared_request"
	} else if planExists {
		out.Builder.StoredGrant = "current_for_request"
		if !plan.hasCurrentGrant(now, cfg.Native.Runner().ExpectedNativeRecipeSHA256()) ||
			(prepared != nil && plan.Grant.Binding != prepared.Facts.Binding) {
			out.Builder.StoredGrant = "not_current_for_request"
			out.NextDecision = "review_stored_launch_grant"
		}
	}
	if request == nil && options.PreparationUnavailable {
		out.Builder.RequestEvidence = "unconfirmed"
		out.NextDecision = "inspect_saved_launch_request"
		return out, nil
	}
	if request != nil {
		out.Builder.RequestEvidence = "matches_admitted_stage"
		out.Builder.RequestSHA256, _ = contracts.Digest(*request)
	}
	if budget != nil && request != nil {
		out.Spend = preRunSpend(out.Spend, *budget, now)
	}
	return out, nil
}

func unreadablePlan(err error) bool {
	return DeliveryInputUnavailable(err) && !errors.Is(err, fs.ErrNotExist)
}

func matchesPreparedRequest(prepared *contracts.LaunchRequest, plan contracts.LaunchRequest) bool {
	if prepared == nil {
		return true
	}
	want, _ := contracts.Digest(*prepared)
	got, _ := contracts.Digest(plan)
	return want == got
}

func preRunWindowOpen(now, enrollmentExpires time.Time, call contracts.DeliveryCall) bool {
	return !now.Before(call.IssuedAt) && now.Before(enrollmentExpires) && now.Before(call.Deadline)
}

func (out *DeliveryPreRun) launchWindowCurrent(now, enrollmentExpires time.Time, call contracts.DeliveryCall) bool {
	if preRunWindowOpen(now, enrollmentExpires, call) {
		return true
	}
	out.LaunchDeadline = nil
	out.Builder.Source, out.Builder.RequestEvidence = "enrolled_profile", "not_inspected"
	out.NextDecision = "inspect_current_owner_status"
	return false
}

// LoadDeliveryPreparation reads the private output of prepare-attempt.
func LoadDeliveryPreparation(path string) (DeliveryPlanPreparation, error) {
	var prepared DeliveryPlanPreparation
	// The CLI response includes indented diagnostics alongside the exact
	// request, while the private dispatch plan has the original contract cap.
	const limit = 4 * jsoninput.MaxBytes
	data, err := readPrivateDeliveryData(path, limit, nil)
	if err != nil {
		return prepared, err
	}
	err = jsoninput.DecodeBounded(data, &prepared, limit)
	return prepared, err
}

func validatePreRunPreparation(native clampNative, call contracts.DeliveryCall, ref contracts.LaunchRef, prepared DeliveryPlanPreparation) (contracts.LaunchRequest, error) {
	request := prepared.Request
	if prepared.PlanWritten || request.PublicTask == nil {
		return request, contracts.Reject(contracts.CodeConflict, "preview requires public-file prepare-attempt output without a grant")
	}
	if request.OutputLimit != publicTaskOutputLimit {
		return request, contracts.Reject(contracts.CodeConflict, "preview output limit differs from prepare-attempt")
	}
	base := request.PublicTask.Task.PreimageSHA256
	if call.DraftRepair != nil {
		base = call.DraftRepair.OriginalReview.BlobSHA256
	}
	draft := ClampNativePlan{SchemaVersion: contracts.Version, Call: prepared.Call, Request: request,
		PromptSHA256: contracts.SHA256([]byte(request.PublicTask.Prompt())), BaseSHA256: base}
	if err := native.validatePreRunPlan(call, ref, draft); err != nil {
		return request, err
	}
	facts := prepared.Facts
	if !facts.Valid() || !matchesPreRunBinding(request, facts.Binding, facts.Effect, native.config.Runner().ExpectedNativeRecipeSHA256()) ||
		facts.ObservedAt.Before(request.IssuedAt) || !facts.Deadline.Equal(request.Deadline) ||
		facts.OutputLimit != request.OutputLimit {
		return request, contracts.Reject(contracts.CodeConflict, "saved grant facts differ from the prepared launch request")
	}
	return request, nil
}

func (n clampNative) readPreRunPlan(call contracts.DeliveryCall, ref contracts.LaunchRef) (ClampNativePlan, error) {
	var plan ClampNativePlan
	root, err := profiles.OpenOutputRoot(n.plans)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return plan, errPrivateDeliveryRead
		}
		var pathError *fs.PathError
		if errors.As(err, &pathError) {
			return plan, privateDeliveryReadError(err)
		}
		return plan, err
	}
	defer root.Close()
	path, limit := privatePlanLocation(call, ref)
	if err := readPrivatePlanAt(path, &plan, limit, root); err != nil {
		return plan, err
	}
	return plan, n.validatePreRunPlan(call, ref, plan)
}

func (n clampNative) validatePreRunPlan(call contracts.DeliveryCall, ref contracts.LaunchRef, plan ClampNativePlan) error {
	if err := n.validatePlan(call, ref, plan); err != nil {
		return err
	}
	if !lima.PreparedModelMatches(plan.Request.Prepared.ConfigSHA256, plan.Request.NativeModel()) {
		return contracts.Reject(contracts.CodeConflict, "saved profile configuration differs from the enrolled model")
	}
	if !lima.SupportsPreparedSubject(plan.Request.Prepared.SubjectRevision) {
		return contracts.Reject(contracts.CodeConflict, "saved profile subject is outside the reviewed fixture")
	}
	return nil
}

func matchesPreRunBinding(request contracts.LaunchRequest, binding policy.Binding, effect policy.Effect, recipeSHA string) bool {
	if request.Prepared == nil {
		return false
	}
	wantEffect := policy.ReviewedGatewayEffect()
	if request.PublicTask != nil && !request.PublicTask.FundedPublicTask {
		wantEffect = policy.SyntheticGatewayEffect()
	}
	invocation, err := request.Invocation()
	return err == nil && binding.Launch == request.Ref && binding.Role == "builder" && binding.CandidateCheckSHA256 == "" &&
		binding.RequestSHA256 == invocation.RequestDigest && binding.HarnessSHA256 == contracts.CodexSmokeSHA256 &&
		binding.RecipeSHA256 == recipeSHA && binding.RunnerID == request.RunnerID && binding.BootID == request.BootID &&
		binding.BaseRevision == request.Prepared.SubjectRevision && binding.ManifestSHA256 == request.Prepared.ManifestSHA256 && effect == wantEffect
}

func (p ClampNativePlan) hasCurrentGrant(now time.Time, recipeSHA string) bool {
	return p.Grant.Valid() && matchesPreRunBinding(p.Request, p.Grant.Binding, p.Grant.Effect, recipeSHA) &&
		!now.Before(p.Grant.NotBefore) && now.Before(p.Grant.ExpiresAt) &&
		!p.Grant.ExpiresAt.Before(p.Request.Deadline) && p.Grant.MaxOutputBytes >= p.Request.OutputLimit
}

func validatePreRunSpendScope(budget spend.PendingEnrollment, cfg ClampDeliveryConfig, ref contracts.LaunchRef, model string, call contracts.DeliveryCall) error {
	terms := budget.Terms
	if terms.Launch != ref || terms.Model != model || terms.ExpiresAt.After(call.Deadline) ||
		budget.Worker.JournalSHA256 != cfg.NativeTarget.JournalID || budget.Worker.StateRoot != cfg.Native.StateRoot {
		return contracts.Reject(contracts.CodeConflict, "spend quote differs from the admitted builder or journal")
	}
	projection := budget.PublicTask
	if budget.FundedPublicTask != nil {
		projection = &budget.FundedPublicTask.Projection
	}
	missingTaskProjection := budget.Quote != nil && projection == nil && call.TaskSHA256 != ""
	if missingTaskProjection ||
		(projection != nil && (projection.Binding.TaskSHA256 != call.TaskSHA256 ||
			projection.Binding.FundedPublicTask != cfg.Native.FundedPublicTaskGateway)) {
		return contracts.Reject(contracts.CodeConflict, "spend quote differs from the admitted task or funded route")
	}
	return nil
}

func validatePreRunSpendBinding(budget spend.PendingEnrollment, request contracts.LaunchRequest) error {
	digest, err := contracts.Digest(request)
	if err != nil || budget.Worker.RequestSHA256 != digest {
		return contracts.Reject(contracts.CodeConflict, "spend quote differs from the prepared request")
	}
	if request.PublicTask != nil {
		exact, err := spend.ReviewPublicTask(*request.PublicTask)
		projection := budget.PublicTask
		if budget.FundedPublicTask != nil {
			projection = &budget.FundedPublicTask.Projection
		}
		if err != nil || projection == nil || *projection != exact ||
			exact.Binding.FundedPublicTask != (budget.FundedPublicTask != nil) ||
			(budget.Quote != nil && budget.Quote.ProjectedRequestSHA256 != exact.RequestSHA256) {
			return contracts.Reject(contracts.CodeConflict, "spend quote differs from the reviewed task projection")
		}
	} else if budget.PublicTask != nil || budget.FundedPublicTask != nil {
		return contracts.Reject(contracts.CodeConflict, "public-task spend quote cannot be used for the clamp")
	} else if budget.Quote != nil {
		exact, err := spend.ReviewedClampProjectionSHA256()
		if err != nil || budget.Quote.ProjectedRequestSHA256 != exact {
			return contracts.Reject(contracts.CodeConflict, "spend quote differs from the reviewed clamp projection")
		}
	}
	return nil
}

func preRunSpend(out PreRunSpend, budget spend.PendingEnrollment, now time.Time) PreRunSpend {
	if budget.Quote == nil {
		return out
	}
	terms := budget.Terms
	out.State, out.QuoteSHA256 = "reviewed_one_call_quote", terms.PricingBasisSHA256
	out.QuoteExpiresAt, out.TermsExpiresAt = &budget.Quote.ExpiresAt, &terms.ExpiresAt
	if now.Before(terms.NotBefore) || !now.Before(terms.ExpiresAt) {
		out.State = "quote_outside_window"
		return out
	}
	if budget.PreviewOnly {
		out.State = "preview_only_quote"
	}
	out.OneCallCeiling = &terms.WorstCaseMicroUSD
	return out
}
