package contracts

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	KindFixture              = "deterministic-fixture"
	KindCodexSmoke           = "codex-smoke-offline"
	KindReviewedCodex        = "codex-reviewed-responses"
	KindPublicTaskCodex      = "codex-public-task-responses"
	ReviewedOutputTokenLimit = 512
	ReviewedArtifactLimit    = 8 * 1024
	CodexSmokeModel          = "gpt-6.2-sol"
	CodexSmokeVersion        = "0.173.0"
	CodexSmokeSHA256         = "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
	MaxLaunchOutput          = 64 * 1024
	MaxLaunchWindow          = 10 * time.Minute

	KindCandidateEdit      = "candidate-edit-fixture"
	CandidateFixtureBase   = "# Disposable factory fixture\n"
	CandidateFixtureResult = CandidateFixtureBase + "\nScoped worker edit.\n"

	LaunchPending       = "pending"
	LaunchRunning       = "running"
	LaunchExited        = "exited"
	LaunchStopped       = "stopped"
	LaunchUnknown       = "unknown"
	LaunchCancelPending = "cancel_pending"

	OutputCaptured = "captured"
	OutputUnknown  = "unknown"
	OutputError    = "error"
)

// LaunchRef identifies one authorized launch of a workflow step. The entire
// identity is bound to backend requests, observations, and stop proofs.
type LaunchRef struct {
	Scope     Scope  `json:"scope"`
	Run       RunRef `json:"run"`
	StepID    string `json:"step_id"`
	AttemptID string `json:"attempt_id"`
	LaunchID  string `json:"launch_id"`
}

func (r LaunchRef) Validate() error {
	if err := r.Scope.Validate(); err != nil {
		return err
	}
	if !opaque(r.Run.WorkflowID, 256) || !opaque(r.Run.RunID, 256) || !slug.MatchString(r.StepID) ||
		!slug.MatchString(r.AttemptID) || !slug.MatchString(r.LaunchID) {
		return Reject(CodeInvalid, "launch requires the run IDs and lowercase step, attempt, and launch slugs")
	}
	return nil
}

// LaunchRequest contains only typed fixture parameters. Credential, command,
// environment, path, and network selection are runner-owned configuration.
type LaunchRequest struct {
	SchemaVersion  int                  `json:"schema_version"`
	Ref            LaunchRef            `json:"ref"`
	Kind           string               `json:"kind"`
	RunnerID       string               `json:"runner_id"`
	BootID         string               `json:"boot_id"`
	IssuedAt       time.Time            `json:"issued_at"`
	Deadline       time.Time            `json:"deadline"`
	OutputLimit    int                  `json:"output_limit"`
	FixtureSeconds int                  `json:"fixture_seconds"`
	ProfileSHA256  string               `json:"profile_sha256,omitempty"`
	Prepared       *PreparedProfile     `json:"prepared_profile,omitempty"`
	PolicySHA256   string               `json:"policy_sha256,omitempty"`
	PublicTask     *PublicTaskInput     `json:"public_task,omitempty"`
	Candidate      *CandidateBinding    `json:"candidate,omitempty"`
	Verification   *CandidateCheck      `json:"verification,omitempty"`
	ClaudeReview   *ClaudeReviewBinding `json:"claude_review,omitempty"`

	CredentialBroker bool               `json:"credential_broker,omitempty"`
	Provider         *ProviderSelection `json:"provider_selection,omitempty"`
}

// ProviderSelection identifies the repository settings used at preparation.
// It contains no credential references. The exact launch digest seals it.
type ProviderSelection struct {
	ConnectionID string `json:"connection_id"`
	RouteID      string `json:"route_id"`
	Revision     string `json:"revision"`
}

// CandidateBinding selects one prepared attempt at its exact enrolled base.
type CandidateBinding struct {
	EnrollmentSHA256 string `json:"enrollment_sha256"`
	BaseRevision     string `json:"base_revision"`
	WorkspaceSHA256  string `json:"workspace_sha256"`
}

// PreparedProfile binds a verified compiler artifact and exact subject base
// to the launch request. The request digest seals it in both journals.
type PreparedProfile struct {
	ManifestSHA256  string `json:"manifest_sha256"`
	SubjectRevision string `json:"subject_revision"`
	ConfigSHA256    string `json:"config_sha256"`
}

func (p PreparedProfile) valid() bool {
	return IsDigest(p.ManifestSHA256) && IsDigest(p.ConfigSHA256) && opaque(p.SubjectRevision, 256)
}

func (r LaunchRequest) Validate() error {
	if err := r.Ref.Validate(); err != nil {
		return err
	}
	if r.SchemaVersion != Version || !slug.MatchString(r.RunnerID) ||
		!slug.MatchString(r.BootID) {
		return Reject(CodeInvalid, "unsupported launch contract, kind, or runner identity")
	}
	if !canonicalTime(r.IssuedAt) || !canonicalTime(r.Deadline) || !r.IssuedAt.Before(r.Deadline) ||
		r.Deadline.Sub(r.IssuedAt) > MaxLaunchWindow {
		return Reject(CodeInvalid, "launch window must be positive, UTC, and at most 10 minutes")
	}
	if r.OutputLimit < 1 || r.OutputLimit > MaxLaunchOutput || r.FixtureSeconds < 0 || r.FixtureSeconds > MaxDelay {
		return Reject(CodeInvalid, "fixture duration and combined output must fit their launch limits")
	}
	switch r.Kind {
	case KindFixture:
		if r.ProfileSHA256 != "" || r.Prepared != nil {
			return Reject(CodeInvalid, "deterministic fixture does not select a native profile")
		}
	case KindCodexSmoke, KindReviewedCodex, KindPublicTaskCodex:
		if !IsDigest(r.ProfileSHA256) || (r.Prepared != nil && !r.Prepared.valid()) {
			return Reject(CodeInvalid, "native smoke requires an exact profile digest")
		}
	case KindClaudeSmoke:
		if !IsDigest(r.ProfileSHA256) || r.Prepared != nil || r.PolicySHA256 != "" || r.OutputLimit < ClaudeSmokeMinOutput {
			return Reject(CodeInvalid, "Claude fixture requires an exact offline profile, at least 1024 bytes of output, and no managed policy or workspace input")
		}
	case KindClaudeReviewer:
		if !IsDigest(r.ProfileSHA256) || r.Prepared == nil || !r.Prepared.valid() ||
			r.ClaudeReview == nil || r.ClaudeReview.Validate() != nil || r.PolicySHA256 != "" ||
			r.OutputLimit < ClaudeSmokeMinOutput {
			return Reject(CodeInvalid, "Claude reviewer requires an exact offline profile, prepared inputs, and no managed policy")
		}
	case KindCandidateEdit:
		if r.ProfileSHA256 != "" || r.Prepared != nil || r.Candidate == nil ||
			!IsDigest(r.Candidate.EnrollmentSHA256) || !opaque(r.Candidate.BaseRevision, 128) ||
			!IsDigest(r.Candidate.WorkspaceSHA256) || r.OutputLimit < len(CandidateFixtureResult) {
			return Reject(CodeInvalid, "candidate edit requires a prepared enrollment and base")
		}
	default:
		return Reject(CodeInvalid, "unsupported launch kind")
	}
	if r.Kind != KindClaudeReviewer && r.ClaudeReview != nil {
		return Reject(CodeInvalid, "Claude review binding requires the offline Claude reviewer")
	}
	if r.Kind != KindCandidateEdit && r.Candidate != nil {
		return Reject(CodeInvalid, "candidate binding requires the candidate edit fixture")
	}
	if IsProposalKind(r.Kind) && (r.PolicySHA256 == "" || r.FixtureSeconds != 0) {
		return Reject(CodeInvalid, "reviewed Responses launch requires a managed policy")
	}
	if (r.Kind == KindPublicTaskCodex) != (r.PublicTask != nil) {
		return Reject(CodeConflict, "only an explicitly selected public task launch may carry task input")
	}
	if r.Provider != nil && (r.Kind != KindPublicTaskCodex ||
		!IsSlug(r.Provider.ConnectionID) || !IsSlug(r.Provider.RouteID) || !IsDigest(r.Provider.Revision)) {
		return Reject(CodeInvalid, "provider selection requires a public task and exact settings revision")
	}
	if r.CredentialBroker && r.Kind != KindReviewedCodex &&
		(r.PublicTask == nil || !r.PublicTask.FundedPublicTask) {
		return Reject(CodeConflict, "credential broker requires an exact reviewed Responses launch")
	}
	if r.PublicTask != nil {
		repair := r.Ref.StepID == "builder-repair" && r.Ref.AttemptID == "two" && r.Ref.LaunchID == "public-file"
		if (r.PublicTask.Repair != nil) != repair {
			return Reject(CodeConflict, "public task repair must use its scheduled second builder launch")
		}
		if r.PublicTask.FundedPublicTask && (r.Ref.StepID != "builder" || r.Ref.AttemptID != "one" || r.Ref.LaunchID != "public-file") {
			return Reject(CodeConflict, "funded public task requires its scheduled initial builder launch")
		}
		if err := r.PublicTask.Validate(); err != nil {
			return err
		}
	}
	if r.Verification != nil && (r.Kind != KindFixture || r.FixtureSeconds != 0 ||
		!r.Verification.valid(r.Ref) || !IsDigest(r.PolicySHA256)) {
		return Reject(CodeInvalid, "candidate verification requires a scoped check, exact policy and deterministic worker")
	}
	if r.PolicySHA256 != "" && (!IsDigest(r.PolicySHA256) || (r.Verification == nil &&
		(!IsNativeKind(r.Kind) || r.Prepared == nil))) {
		return Reject(CodeInvalid, "managed policy requires an exact prepared profile or candidate check")
	}
	return nil
}

// ReviewedClampPrompt is the only application text the first reviewed
// Responses pilot may send. The worker's generated developer and environment
// context are excluded from the priced projection.
const ReviewedClampPrompt = "Propose one change to the public fixture percent.py. The complete base file is:\n" +
	"def clamp_percent(value):\n    return value\n\n" +
	"Preserve the clamp_percent(value) API. For integer input, return a value clamped to the inclusive " +
	"range 0 to 100, leaving values in range unchanged. Return the complete replacement percent.py " +
	"as raw UTF-8 Python with a trailing LF. No Markdown fences, commentary, other files, or tool calls."

func IsNativeKind(kind string) bool {
	return kind == KindCodexSmoke || IsProposalKind(kind)
}

func IsProposalKind(kind string) bool {
	return kind == KindReviewedCodex || kind == KindPublicTaskCodex
}

// LaunchAuthorization is the independently evaluated allow decision for one
// exact managed request. Its digests identify the reviewed grant and actual
// facts without storing their contents in the worker journal.
type LaunchAuthorization struct {
	SchemaVersion  int    `json:"schema_version"`
	Allowed        bool   `json:"allowed"`
	RequestSHA256  string `json:"request_sha256"`
	PolicySHA256   string `json:"policy_sha256"`
	GrantSHA256    string `json:"grant_sha256"`
	FactsSHA256    string `json:"facts_sha256"`
	DecisionSHA256 string `json:"decision_sha256"`
}

func (a LaunchAuthorization) Validate(requestDigest, policyDigest string) error {
	if a.SchemaVersion != Version || !a.Allowed ||
		!IsDigest(a.RequestSHA256) || a.RequestSHA256 != requestDigest ||
		!IsDigest(a.PolicySHA256) || a.PolicySHA256 != policyDigest ||
		!IsDigest(a.GrantSHA256) || !IsDigest(a.FactsSHA256) || !IsDigest(a.DecisionSHA256) {
		return Reject(CodeInvalid, "managed launch requires a valid allow decision bound to its request and policy")
	}
	return nil
}

// LaunchInvocation adds deterministic, systemd-safe identities to the validated
// request. A backend must independently check its live runner and boot ID.
type LaunchInvocation struct {
	Request       LaunchRequest        `json:"request"`
	RequestDigest string               `json:"request_digest"`
	UnitName      string               `json:"unit_name"`
	Authorization *LaunchAuthorization `json:"authorization,omitempty"`
}

func (in LaunchInvocation) CompanionUnit() string {
	return strings.TrimSuffix(in.UnitName, ".service") + "-gate.service"
}

func (r LaunchRequest) Invocation() (LaunchInvocation, error) {
	if err := r.Validate(); err != nil {
		return LaunchInvocation{}, err
	}
	requestDigest, err := Digest(r)
	if err != nil {
		return LaunchInvocation{}, err
	}
	unitDigest, err := Digest(r.Ref)
	if err != nil {
		return LaunchInvocation{}, err
	}
	return LaunchInvocation{Request: r, RequestDigest: requestDigest, UnitName: "factory-" + unitDigest + ".service"}, nil
}

// OutputSummary reports only bounded capture metadata, never console text.
type OutputSummary struct {
	Status       string `json:"status"`
	StdoutBytes  int    `json:"stdout_bytes"`
	StderrBytes  int    `json:"stderr_bytes"`
	Truncated    bool   `json:"truncated"`
	StdoutSHA256 string `json:"stdout_sha256,omitempty"`
	StderrSHA256 string `json:"stderr_sha256,omitempty"`
}

// StopProof applies only to this exact invocation and boot. StartFenced is
// durable backend evidence that a delayed start cannot recreate the process
// after the unit and cgroup have been observed absent.
type StopProof struct {
	UnitAbsent   bool `json:"unit_absent"`
	CgroupAbsent bool `json:"cgroup_absent"`
	StartFenced  bool `json:"start_fenced"`
}

func (p *StopProof) Complete() bool {
	return p != nil && p.UnitAbsent && p.CgroupAbsent && p.StartFenced
}

// RunnerObservation is evidence returned by the trusted runner. Exit and missing
// liveness do not by themselves prove the guest cgroup is gone.
type RunnerObservation struct {
	Ref           LaunchRef          `json:"ref"`
	RequestDigest string             `json:"request_digest"`
	RunnerID      string             `json:"runner_id"`
	BootID        string             `json:"boot_id"`
	UnitName      string             `json:"unit_name"`
	InvocationID  string             `json:"invocation_id,omitempty"`
	State         string             `json:"state"`
	ObservedAt    time.Time          `json:"observed_at"`
	HeartbeatAt   *time.Time         `json:"heartbeat_at,omitempty"`
	ExitCode      *int               `json:"exit_code,omitempty"`
	Output        OutputSummary      `json:"output"`
	StopProof     *StopProof         `json:"stop_proof,omitempty"`
	Native        *NativeObservation `json:"native,omitempty"`

	Claude       *ClaudeFixtureObservation `json:"claude,omitempty"`
	Candidate    *CandidateObservation     `json:"candidate,omitempty"`
	Verification *CandidateCheckResult     `json:"verification,omitempty"`
}

// CandidateObservation is independently checked by the guest root supervisor.
type CandidateObservation struct {
	WorkspaceAbsent bool   `json:"workspace_absent"`
	ResultSHA256    string `json:"result_sha256,omitempty"`
	Result          []byte `json:"result,omitempty"`
}

// NativeObservation identifies the keyless fixture's companion responder. The
// primary StopProof applies to both units and their cgroups for this kind.
type NativeObservation struct {
	Prepared              *PreparedProfile       `json:"prepared_profile,omitempty"`
	FilesVerified         bool                   `json:"files_verified,omitempty"`
	EffectiveProfile      *NativeProfileReadback `json:"effective_profile,omitempty"`
	ProfileSHA256         string                 `json:"profile_sha256"`
	CompanionUnit         string                 `json:"companion_unit"`
	CompanionInvocationID string                 `json:"companion_invocation_id,omitempty"`
	CompanionAbsent       bool                   `json:"companion_absent"`
	Result                *NativeResult          `json:"result,omitempty"`
	ProviderResult        *ProviderResult        `json:"provider_result,omitempty"`
}

// NativeProfileReadback records only allowlisted observations from the exact
// isolated fixture. The compiled endpoint is kept separate from the route used.
type NativeProfileReadback struct {
	ManifestSHA256             string            `json:"manifest_sha256"`
	ConfigSHA256               string            `json:"config_sha256"`
	HarnessVersion             string            `json:"harness_version"`
	HarnessSHA256              string            `json:"harness_sha256"`
	DeclaredUpstream           string            `json:"declared_upstream"`
	Model                      string            `json:"model"`
	ApprovalPolicy             string            `json:"approval_policy"`
	Sandbox                    string            `json:"sandbox"`
	SkillAliases               []string          `json:"skill_aliases"`
	NetworkAccess              *bool             `json:"network_access"`
	HooksDisabled              bool              `json:"hooks_disabled"`
	ShellDisabled              bool              `json:"shell_disabled"`
	ExtensionsDisabled         bool              `json:"extensions_disabled"`
	RequestRetries             *int              `json:"request_retries"`
	StreamRetries              *int              `json:"stream_retries"`
	UnboundedConnectionRetries *bool             `json:"unbounded_connection_retries"`
	Route                      NativeEffectRoute `json:"route"`
	MCP                        NativeMCPDenyAll  `json:"mcp"`
}

type NativeEffectRoute struct {
	Protocol  string `json:"protocol"`
	Transport string `json:"transport"`
	Upstream  string `json:"upstream"`
	AuthMode  string `json:"auth_mode"`
	Authority string `json:"authority"`
}

type NativeMCPDenyAll struct {
	Mode      string   `json:"mode"`
	Servers   []string `json:"servers"`
	Tools     []string `json:"tools"`
	Schemas   []string `json:"schemas"`
	Resources []string `json:"resources"`
}

// NativeResult contains synthetic fixture evidence. Its counts are never
// attributable to a provider or an inference budget.
type NativeResult struct {
	ArtifactSHA256 string `json:"artifact_sha256"`
	Model          string `json:"model"`
	UsageSource    string `json:"usage_source"`
	InputTokens    int    `json:"input_tokens"`
	OutputTokens   int    `json:"output_tokens"`
}

// ProviderResult describes the observed provider stream and the matching
// native artifact. An absent Usage is unknown and conveys no refund authority.
type ProviderResult struct {
	Artifact       []byte         `json:"artifact"`
	ArtifactSHA256 string         `json:"artifact_sha256"`
	Model          string         `json:"model"`
	RequestID      string         `json:"request_id"`
	ResponseID     string         `json:"response_id"`
	Usage          *ProviderUsage `json:"usage"`
}

type ProviderUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	CachedTokens    *int `json:"cached_tokens,omitempty"`
	ReasoningTokens *int `json:"reasoning_tokens,omitempty"`
}

var providerModel = regexp.MustCompile(`^` + regexp.QuoteMeta(CodexSmokeModel) + `(-[0-9]{4}-[0-9]{2}-[0-9]{2})?$`)

// MatchesProviderModel reports whether the pinned worker accepts the provider's
// observed model label for the requested model.
func MatchesProviderModel(expected, observed string) bool {
	if expected == PublicTaskLunaModel {
		return observed == expected
	}
	return expected == CodexSmokeModel && providerModel.MatchString(observed)
}

var providerCorrelation = regexp.MustCompile(`^(req|resp)_[A-Za-z0-9_-]{1,120}$`)

func (o RunnerObservation) Validate(in LaunchInvocation) error {
	r := in.Request
	if o.Ref != r.Ref || o.RequestDigest != in.RequestDigest || o.RunnerID != r.RunnerID ||
		o.BootID != r.BootID || o.UnitName != in.UnitName {
		return Reject(CodeConflict, "runner observation belongs to a different launch or boot")
	}
	if !canonicalTime(o.ObservedAt) || o.ObservedAt.Before(r.IssuedAt) ||
		(o.InvocationID != "" && !slug.MatchString(o.InvocationID)) {
		return Reject(CodeInvalid, "invalid observation time or invocation identity")
	}
	switch o.State {
	case LaunchRunning, LaunchExited:
		if o.InvocationID == "" {
			return Reject(CodeInvalid, "running and exited observations require the exact invocation identity")
		}
	case LaunchStopped:
		if !o.StopProof.Complete() {
			return Reject(CodeUnknown, "stopped observation lacks complete backend proof")
		}
	case LaunchUnknown:
	default:
		return Reject(CodeInvalid, "unsupported runner state")
	}
	if o.StopProof != nil && o.State != LaunchStopped && o.State != LaunchExited {
		return Reject(CodeInvalid, "stop proof is incompatible with runner state")
	}
	if o.HeartbeatAt != nil && (o.State != LaunchRunning || !canonicalTime(*o.HeartbeatAt) ||
		o.HeartbeatAt.Before(r.IssuedAt) || o.HeartbeatAt.After(o.ObservedAt)) {
		return Reject(CodeInvalid, "invalid heartbeat time")
	}
	if o.ExitCode != nil && ((o.State != LaunchExited && o.State != LaunchStopped) ||
		*o.ExitCode < 0 || *o.ExitCode > 255) {
		return Reject(CodeInvalid, "invalid exit status")
	}
	if err := o.validateNative(in); err != nil {
		return err
	}
	if err := o.validateClaude(in); err != nil {
		return err
	}
	if c := o.Candidate; c != nil {
		if r.Kind != KindCandidateEdit || !o.StopProof.Complete() || !c.WorkspaceAbsent ||
			((c.ResultSHA256 != "" || len(c.Result) != 0) && (o.State != LaunchExited || o.ExitCode == nil || *o.ExitCode != 0 ||
				string(c.Result) != CandidateFixtureResult || c.ResultSHA256 != SHA256(c.Result))) {
			return Reject(CodeConflict, "candidate edit evidence does not match the exact stop proof and fixed result")
		}
	} else if r.Kind == KindCandidateEdit && (o.StopProof.Complete() || (o.ExitCode != nil && *o.ExitCode == 0)) {
		return Reject(CodeUnknown, "candidate edit cleanup or result is unconfirmed")
	}
	if err := o.validateVerification(in); err != nil {
		return err
	}
	return o.Output.validate(r.OutputLimit)
}

func (o RunnerObservation) validateNative(in LaunchInvocation) error {
	n := o.Native
	if !IsNativeKind(in.Request.Kind) {
		if n != nil {
			return Reject(CodeConflict, "deterministic fixture returned native evidence")
		}
		return nil
	}
	if n == nil && o.State == LaunchUnknown {
		return nil
	}
	if n == nil || n.ProfileSHA256 != in.Request.ProfileSHA256 || n.CompanionUnit != in.CompanionUnit() ||
		(n.CompanionInvocationID != "" && !slug.MatchString(n.CompanionInvocationID)) ||
		(o.State == LaunchRunning && n.CompanionInvocationID == "") ||
		(n.CompanionAbsent != o.StopProof.Complete()) {
		return Reject(CodeConflict, "native companion evidence does not match the launch or stop proof")
	}
	if (n.Prepared == nil) != (in.Request.Prepared == nil) ||
		(n.Prepared != nil && *n.Prepared != *in.Request.Prepared) ||
		(n.FilesVerified && n.Prepared == nil) ||
		(in.Request.Prepared != nil && (o.State == LaunchRunning || n.Result != nil) && !n.FilesVerified) {
		return Reject(CodeConflict, "prepared native evidence does not match the verified launched files")
	}
	model := in.Request.NativeModel()
	if e := n.EffectiveProfile; e != nil && (!n.FilesVerified || e.ManifestSHA256 != n.Prepared.ManifestSHA256 ||
		e.ConfigSHA256 != n.Prepared.ConfigSHA256 || !e.valid(model)) {
		return Reject(CodeConflict, "effective native profile does not match the verified fixture")
	}
	if p := n.ProviderResult; p != nil {
		if !IsProposalKind(in.Request.Kind) || n.Result != nil || n.EffectiveProfile == nil || n.EffectiveProfile.Route.Authority != "host-gateway" ||
			o.State != LaunchExited || o.ExitCode == nil || *o.ExitCode != 0 || !n.CompanionAbsent || n.CompanionInvocationID == "" ||
			len(p.Artifact) < 1 || len(p.Artifact) > ReviewedArtifactLimit || !utf8.Valid(p.Artifact) || p.ArtifactSHA256 != SHA256(p.Artifact) || !MatchesProviderModel(model, p.Model) ||
			!strings.HasPrefix(p.RequestID, "req_") || !providerCorrelation.MatchString(p.RequestID) ||
			!strings.HasPrefix(p.ResponseID, "resp_") || !providerCorrelation.MatchString(p.ResponseID) ||
			(p.Usage != nil && (p.Usage.InputTokens < 0 || p.Usage.InputTokens > 2_000_000 || p.Usage.OutputTokens < 0 || p.Usage.OutputTokens > ReviewedOutputTokenLimit ||
				(p.Usage.CachedTokens != nil && (*p.Usage.CachedTokens < 0 || *p.Usage.CachedTokens > p.Usage.InputTokens)) ||
				(p.Usage.ReasoningTokens != nil && (*p.Usage.ReasoningTokens < 0 || *p.Usage.ReasoningTokens > p.Usage.OutputTokens)))) {
			return Reject(CodeConflict, "unverified provider completion or usage")
		}
	}
	if r := n.Result; r != nil && (in.Request.Kind != KindCodexSmoke || o.State != LaunchExited || o.ExitCode == nil || *o.ExitCode != 0 ||
		!n.CompanionAbsent || n.CompanionInvocationID == "" || !IsDigest(r.ArtifactSHA256) || r.Model != CodexSmokeModel ||
		r.UsageSource != "synthetic" || r.InputTokens < 1 || r.InputTokens > 65536 || r.OutputTokens < 1 || r.OutputTokens > 256) {
		return Reject(CodeInvalid, "native result requires completed synthetic evidence")
	}
	return nil
}

var nativePort = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)

func (e NativeProfileReadback) valid(model string) bool {
	portText, ok := strings.CutPrefix(e.Route.Upstream, "http://127.0.0.1:")
	portText, suffix := strings.CutSuffix(portText, "/v1")
	return ok && suffix && nativePort.MatchString(portText) && (len(portText) < 5 || portText <= "65535") &&
		e.HarnessVersion == CodexSmokeVersion && e.HarnessSHA256 == CodexSmokeSHA256 && e.Model == model &&
		e.DeclaredUpstream == "https://api.openai.com/v1" && e.ApprovalPolicy == "never" && e.Sandbox == "read-only" &&
		slices.Equal(e.SkillAliases, []string{"factory-review", "project-review"}) &&
		e.NetworkAccess != nil && !*e.NetworkAccess && e.HooksDisabled && e.ShellDisabled && e.ExtensionsDisabled &&
		e.RequestRetries != nil && *e.RequestRetries == 0 && e.StreamRetries != nil && *e.StreamRetries == 0 &&
		e.UnboundedConnectionRetries != nil && !*e.UnboundedConnectionRetries &&
		e.Route.Protocol == "openai-responses" && e.Route.Transport == "http" && e.Route.AuthMode == "synthetic-bearer" &&
		(e.Route.Authority == "loopback" || e.Route.Authority == "host-gateway") &&
		e.MCP.Mode == "disabled" && e.MCP.Servers != nil && e.MCP.Tools != nil && e.MCP.Schemas != nil && e.MCP.Resources != nil &&
		len(e.MCP.Servers)+len(e.MCP.Tools)+len(e.MCP.Schemas)+len(e.MCP.Resources) == 0
}

func (o OutputSummary) validate(limit int) error {
	switch o.Status {
	case OutputCaptured:
	case OutputUnknown, OutputError:
		if o.StdoutBytes != 0 || o.StderrBytes != 0 || o.StdoutSHA256 != "" || o.StderrSHA256 != "" || o.Truncated {
			return Reject(CodeInvalid, "uncertain output cannot claim capture data")
		}
	default:
		return Reject(CodeInvalid, "unsupported output state")
	}
	if o.StdoutBytes < 0 || o.StdoutBytes > limit || o.StderrBytes < 0 || o.StderrBytes > limit-o.StdoutBytes ||
		((o.StdoutBytes != 0 || o.StdoutSHA256 != "") && !IsDigest(o.StdoutSHA256)) ||
		((o.StderrBytes != 0 || o.StderrSHA256 != "") && !IsDigest(o.StderrSHA256)) {
		return Reject(CodeInvalid, "invalid or out-of-budget captured output")
	}
	return nil
}

// LaunchReceipt combines host journal state and the last accepted runner
// observation. An occupied lease remains reserved even when the process status
// and output are unknown.
type LaunchReceipt struct {
	SchemaVersion     int                  `json:"schema_version"`
	Ref               LaunchRef            `json:"ref"`
	RequestDigest     string               `json:"request_digest"`
	RunnerID          string               `json:"runner_id"`
	BootID            string               `json:"boot_id"`
	UnitName          string               `json:"unit_name"`
	State             string               `json:"state"`
	CheckedAt         time.Time            `json:"checked_at"`
	Deadline          time.Time            `json:"deadline"`
	DeadlineElapsed   bool                 `json:"deadline_elapsed"`
	CancelRequestedAt *time.Time           `json:"cancel_requested_at,omitempty"`
	LeaseOccupied     bool                 `json:"lease_occupied"`
	Reason            string               `json:"reason,omitempty"`
	Observation       *RunnerObservation   `json:"observation,omitempty"`
	Authorization     *LaunchAuthorization `json:"authorization,omitempty"`

	BrokerRevocationPending   bool `json:"broker_revocation_pending,omitempty"`
	BrokerRevocationConfirmed bool `json:"broker_revocation_confirmed,omitempty"`
}
