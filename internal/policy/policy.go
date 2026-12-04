// Package policy evaluates a sealed, default-deny rule for one synthetic launch.
package policy

import (
	"context"
	_ "embed"
	"regexp"
	"slices"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
)

const (
	Version          = 1
	evaluationBudget = 2 * time.Second
	policyTimeFormat = "2006-01-02T15:04:05.000000000Z"

	ReasonAllowed     = "exact_grant"
	ReasonDenied      = "grant_mismatch_or_bounds"
	ReasonInvalid     = "invalid_input"
	ReasonUnavailable = "policy_unavailable"
)

//go:embed launch.rego
var rules string

var (
	ruleDigest  = contracts.SHA256([]byte(rules))
	slug        = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	gitObjectID = regexp.MustCompile(`^[0-9a-f]{1,256}$`)
)

// Binding ties this decision to a reviewed profile and a measured launch.
// Its Git identity is an exact object ID resolved by the controller.
type Binding struct {
	Launch               contracts.LaunchRef `json:"launch"`
	BaseRevision         string              `json:"base_revision"`
	Role                 string              `json:"role"`
	ManifestSHA256       string              `json:"manifest_sha256"`
	ContextSHA256        string              `json:"context_sha256"`
	HarnessSHA256        string              `json:"harness_sha256"`
	RequestSHA256        string              `json:"request_sha256"`
	RecipeSHA256         string              `json:"recipe_sha256"`
	RunnerID             string              `json:"runner_id"`
	BootID               string              `json:"boot_id"`
	CandidateCheckSHA256 string              `json:"candidate_check_sha256,omitempty"`
}

// Effect reports the effective fixture boundaries, independently of prompt or
// role intent. Every field is explicit so a missing fact cannot imply denial.
type Effect struct {
	Kind             string `json:"kind"`
	WorktreeAccess   string `json:"worktree_access"`
	Network          string `json:"network"`
	ModelRoute       string `json:"model_route"`
	MCPRoute         string `json:"mcp_route"`
	Credentials      string `json:"credentials"`
	RepositoryWrites string `json:"repository_writes"`
	Publication      string `json:"publication"`
}

func FixtureEffect() Effect {
	return Effect{
		Kind: "synthetic-read-only", WorktreeAccess: "read-only", Network: "loopback-only",
		ModelRoute: "synthetic-responses", MCPRoute: "disabled", Credentials: "synthetic-only",
		RepositoryWrites: "denied", Publication: "denied",
	}
}

func SyntheticGatewayEffect() Effect {
	effect := FixtureEffect()
	effect.Network = "loopback-and-private-relay"
	effect.ModelRoute = "synthetic-host-gateway"
	effect.Credentials = "dummy-launch-only"
	return effect
}

func CandidateCheckEffect() Effect {
	return Effect{
		Kind: "candidate-check", WorktreeAccess: "read-only", Network: "loopback-only",
		ModelRoute: "disabled", MCPRoute: "disabled", Credentials: "none",
		RepositoryWrites: "denied", Publication: "denied",
	}
}

// ReviewedGatewayEffect describes the one read-only Responses pilot. Its
// worker bearer authorizes only the measured host gateway and active launch.
func ReviewedGatewayEffect() Effect {
	effect := SyntheticGatewayEffect()
	effect.Kind = "reviewed-provider-read-only"
	effect.ModelRoute = "reviewed-provider-responses"
	effect.Credentials = "launch-only"
	return effect
}

// Grant is reviewed separately from the launch request and its measured facts.
type Grant struct {
	SchemaVersion  int       `json:"schema_version"`
	GrantID        string    `json:"grant_id"`
	Binding        Binding   `json:"binding"`
	Effect         Effect    `json:"effect"`
	NotBefore      time.Time `json:"not_before"`
	ExpiresAt      time.Time `json:"expires_at"`
	MaxOutputBytes int       `json:"max_output_bytes"`
}

// Facts are supplied by the trusted controller and runner for the actual
// launch. They contain no task text or model output.
type Facts struct {
	SchemaVersion int       `json:"schema_version"`
	Binding       Binding   `json:"binding"`
	Effect        Effect    `json:"effect"`
	ObservedAt    time.Time `json:"observed_at"`
	Deadline      time.Time `json:"deadline"`
	OutputLimit   int       `json:"output_limit"`
}

type Decision struct {
	SchemaVersion int    `json:"schema_version"`
	Allowed       bool   `json:"allowed"`
	Reason        string `json:"reason"`
	GrantSHA256   string `json:"grant_sha256,omitempty"`
	FactsSHA256   string `json:"facts_sha256,omitempty"`
	PolicySHA256  string `json:"policy_sha256"`
	Digest        string `json:"digest,omitempty"`
}

// Evaluator uses only the embedded rule. Callers cannot provide modules,
// built-ins or policy data. A prepared evaluator can serve concurrent requests.
type Evaluator struct {
	query *rego.PreparedEvalQuery
}

func New(ctx context.Context) (*Evaluator, error) {
	ctx, cancel := context.WithTimeout(ctx, evaluationBudget)
	defer cancel()
	capabilities := ast.CapabilitiesForThisVersion()
	capabilities.AllowNet = []string{}
	capabilities.Builtins = slices.DeleteFunc(capabilities.Builtins, func(b *ast.Builtin) bool {
		switch b.Name {
		case "eq", "equal", "lt", "lte":
			return false
		default:
			return true
		}
	})
	query, err := rego.New(
		rego.Query("data.factory.managed_launch.allow"),
		rego.Module("launch.rego", rules),
		rego.Capabilities(capabilities),
		rego.Strict(true),
		rego.StrictBuiltinErrors(true),
	).PrepareForEval(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeUnknown, "managed launch policy is unavailable", err)
	}
	return &Evaluator{query: &query}, nil
}

// Digest identifies the embedded policy for enrollment before a launch.
func Digest() string { return ruleDigest }

func (e *Evaluator) Digest() string { return Digest() }

func (e *Evaluator) Evaluate(ctx context.Context, grant Grant, facts Facts) (Decision, error) {
	ctx, cancel := context.WithTimeout(ctx, evaluationBudget)
	defer cancel()
	d := Decision{SchemaVersion: Version, PolicySHA256: e.Digest()}
	if !grant.Valid() || !facts.Valid() {
		d.Reason = ReasonInvalid
		return seal(d, contracts.Reject(contracts.CodeInvalid, "invalid managed launch grant or measured facts"))
	}

	var err error
	d.GrantSHA256, err = contracts.Digest(grant)
	if err != nil {
		return unavailable(d, err)
	}
	d.FactsSHA256, err = contracts.Digest(facts)
	if err != nil {
		return unavailable(d, err)
	}
	if err := ctx.Err(); err != nil {
		return unavailable(d, err)
	}
	if e == nil || e.query == nil {
		return unavailable(d, nil)
	}
	// Fixed-width UTC encoding preserves clock ordering down to a nanosecond.
	input := struct {
		Grant      Grant  `json:"grant"`
		Facts      Facts  `json:"facts"`
		NotBefore  string `json:"not_before"`
		ExpiresAt  string `json:"expires_at"`
		ObservedAt string `json:"observed_at"`
		Deadline   string `json:"deadline"`
	}{
		Grant: grant, Facts: facts, NotBefore: grant.NotBefore.Format(policyTimeFormat),
		ExpiresAt: grant.ExpiresAt.Format(policyTimeFormat), ObservedAt: facts.ObservedAt.Format(policyTimeFormat),
		Deadline: facts.Deadline.Format(policyTimeFormat),
	}
	result, err := e.query.Eval(ctx, rego.EvalInput(input))
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return unavailable(d, err)
	}
	if len(result) != 1 || len(result[0].Expressions) != 1 || len(result[0].Bindings) != 0 {
		return unavailable(d, nil)
	}
	allow, ok := result[0].Expressions[0].Value.(bool)
	if !ok {
		return unavailable(d, nil)
	}
	d.Allowed = allow
	if allow {
		d.Reason = ReasonAllowed
	} else {
		d.Reason = ReasonDenied
	}
	return seal(d, nil)
}

func unavailable(d Decision, err error) (Decision, error) {
	d.Reason = ReasonUnavailable
	return seal(d, contracts.WithCause(contracts.CodeUnknown, "managed launch policy evaluation did not complete", err))
}

func seal(d Decision, evaluationErr error) (Decision, error) {
	digest, err := contracts.Digest(d)
	if err != nil {
		d.Allowed = false
		d.Reason = ReasonUnavailable
		return d, contracts.WithCause(contracts.CodeUnknown, "cannot bind managed launch evidence", err)
	}
	d.Digest = digest
	return d, evaluationErr
}

// Valid checks the shape of the saved grant. Authorization also requires evaluating it.
func (grant Grant) Valid() bool {
	return grant.SchemaVersion == Version && slug.MatchString(grant.GrantID) &&
		validBinding(grant.Binding) && validEffect(grant.Effect) &&
		validWindow(grant.NotBefore, grant.ExpiresAt) && validOutput(grant.MaxOutputBytes)
}

// Valid checks the shape of saved facts without evaluating managed launch policy.
func (facts Facts) Valid() bool {
	return facts.SchemaVersion == Version && validBinding(facts.Binding) && validEffect(facts.Effect) &&
		validWindow(facts.ObservedAt, facts.Deadline) && validOutput(facts.OutputLimit)
}

func validBinding(b Binding) bool {
	if b.Launch.Validate() != nil || !gitObjectID.MatchString(b.BaseRevision) || !slug.MatchString(b.Role) ||
		!contracts.IsDigest(b.RequestSHA256) || !contracts.IsDigest(b.RecipeSHA256) ||
		!slug.MatchString(b.RunnerID) || !slug.MatchString(b.BootID) {
		return false
	}
	if b.CandidateCheckSHA256 != "" {
		return contracts.IsDigest(b.CandidateCheckSHA256) && b.ManifestSHA256 == "" && b.ContextSHA256 == "" && b.HarnessSHA256 == ""
	}
	return contracts.IsDigest(b.ManifestSHA256) && contracts.IsDigest(b.ContextSHA256) && contracts.IsDigest(b.HarnessSHA256)
}

func validEffect(effect Effect) bool {
	for _, value := range []string{effect.Kind, effect.WorktreeAccess, effect.Network, effect.ModelRoute,
		effect.MCPRoute, effect.Credentials, effect.RepositoryWrites, effect.Publication} {
		if !slug.MatchString(value) {
			return false
		}
	}
	return true
}

func validWindow(start, end time.Time) bool {
	return start.Location() == time.UTC && end.Location() == time.UTC &&
		start.Year() >= 1970 && end.Year() <= 9999 && start.Before(end) &&
		end.Sub(start) <= contracts.MaxLaunchWindow
}

func validOutput(limit int) bool {
	return limit > 0 && limit <= contracts.MaxLaunchOutput
}
