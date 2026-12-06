// Package launchpolicy applies the controller decision for the supervised synthetic fixture.
package launchpolicy

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

// Authorize runs on the trusted host, after profile verification and the
// read-only runner identity check. The guest receives neither grants nor policy.
func Authorize(ctx context.Context, grant policy.Grant, request contracts.LaunchRequest, manifest profiles.Manifest, identity lima.Identity, now time.Time) (*contracts.LaunchAuthorization, error) {
	facts, err := Inspect(request, manifest, identity, now)
	if err != nil {
		return nil, err
	}
	return AuthorizeFacts(ctx, grant, facts)
}

// AuthorizeFacts evaluates facts already measured from reviewed operator input.
func AuthorizeFacts(ctx context.Context, grant policy.Grant, facts policy.Facts) (*contracts.LaunchAuthorization, error) {
	evaluator, err := policy.New(ctx)
	if err != nil {
		return nil, err
	}
	decision, err := evaluator.Evaluate(ctx, grant, facts)
	if err != nil {
		return nil, err
	}
	if !decision.Allowed {
		return nil, contracts.Reject(contracts.CodeConflict, "managed launch denied by the operator grant, decision "+decision.Digest)
	}
	return &contracts.LaunchAuthorization{
		SchemaVersion: contracts.Version, Allowed: true, RequestSHA256: facts.Binding.RequestSHA256,
		PolicySHA256: decision.PolicySHA256, GrantSHA256: decision.GrantSHA256,
		FactsSHA256: decision.FactsSHA256, DecisionSHA256: decision.Digest,
	}, nil
}

// InspectVerification builds policy facts after the candidate package verifies
// the reviewed commit and exact fixture blob. It selects no native harness.
func InspectVerification(request contracts.LaunchRequest, identity lima.Identity, now time.Time) (policy.Facts, error) {
	return InspectVerificationFor(request, identity, now, lima.CandidateCheckSHA256())
}

// InspectVerificationFor binds the independently configured approved check.
func InspectVerificationFor(request contracts.LaunchRequest, identity lima.Identity, now time.Time, approvedCheckSHA256 string) (policy.Facts, error) {
	in, err := request.Invocation()
	if err != nil {
		return policy.Facts{}, err
	}
	check := request.Verification
	if check == nil || request.PolicySHA256 != policy.Digest() || check.CheckSHA256 != approvedCheckSHA256 ||
		identity.RunnerID != request.RunnerID || identity.BootID != request.BootID || identity.NativeProfileSHA256 != "" ||
		identity.SyntheticGateway || identity.ReviewedGateway || identity.PublicTaskGateway || identity.FundedPublicTaskGateway {
		return policy.Facts{}, contracts.Reject(contracts.CodeConflict, "candidate check differs from its reviewed policy, definition or runner")
	}
	digest, err := contracts.Digest(check)
	if err != nil {
		return policy.Facts{}, err
	}
	return policy.Facts{
		SchemaVersion: policy.Version, Deadline: request.Deadline, ObservedAt: now,
		OutputLimit: request.OutputLimit, Effect: policy.CandidateCheckEffect(),
		Binding: policy.Binding{Launch: request.Ref, BaseRevision: check.BaseRevision, Role: "verifier",
			RequestSHA256: in.RequestDigest, RecipeSHA256: identity.RecipeSHA256, RunnerID: identity.RunnerID,
			BootID: identity.BootID, CandidateCheckSHA256: digest},
	}, nil
}

// Inspect builds policy facts from a verified profile and measured runner.
func Inspect(request contracts.LaunchRequest, manifest profiles.Manifest, identity lima.Identity, now time.Time) (policy.Facts, error) {
	in, err := request.Invocation()
	if err != nil {
		return policy.Facts{}, err
	}
	if !contracts.IsNativeKind(request.Kind) || (request.Kind == contracts.KindReviewedCodex) != identity.ReviewedGateway ||
		(request.Kind == contracts.KindPublicTaskCodex) != (identity.PublicTaskGateway || identity.FundedPublicTaskGateway) ||
		request.CredentialBroker != identity.CredentialBroker ||
		(identity.FundedPublicTaskGateway && (identity.SyntheticGateway || identity.ReviewedGateway || identity.PublicTaskGateway)) ||
		request.Prepared == nil || (request.PublicTask != nil &&
		(request.PublicTask.Model != identity.PublicTaskModel || request.PublicTask.FundedPublicTask != identity.FundedPublicTaskGateway)) ||
		manifest.ModelRoute.Model != request.NativeModel() || !lima.PreparedModelMatches(request.Prepared.ConfigSHA256, request.NativeModel()) ||
		request.PolicySHA256 != policy.Digest() || manifest.PolicySHA256 != request.PolicySHA256 ||
		manifest.Launch != request.Ref || manifest.Digest != request.Prepared.ManifestSHA256 ||
		manifest.SubjectRevision != request.Prepared.SubjectRevision || manifest.MCPRoute != profiles.MCPDisabled ||
		identity.RunnerID != request.RunnerID || identity.BootID != request.BootID ||
		identity.NativeProfileSHA256 != identity.ExpectedNativeProfileSHA256() || request.ProfileSHA256 != identity.NativeProfileSHA256 {
		return policy.Facts{}, contracts.Reject(contracts.CodeConflict, "managed request differs from the verified profile, policy or runner")
	}

	// This is the effective fixed recipe selected above. The native profile's
	// declared HTTPS provider and the role's write intent confer no authority.
	effect := policy.FixtureEffect()
	if identity.ReviewedGateway || identity.FundedPublicTaskGateway {
		effect = policy.ReviewedGatewayEffect()
	} else if identity.SyntheticGateway || identity.PublicTaskGateway {
		effect = policy.SyntheticGatewayEffect()
	}
	return policy.Facts{
		SchemaVersion: policy.Version, Deadline: request.Deadline, ObservedAt: now,
		OutputLimit: request.OutputLimit, Effect: effect,
		Binding: policy.Binding{
			Launch: manifest.Launch, BaseRevision: manifest.SubjectRevision, Role: manifest.Role,
			ManifestSHA256: manifest.Digest, ContextSHA256: manifest.ContextSHA256,
			HarnessSHA256: manifest.HarnessSHA256, RequestSHA256: in.RequestDigest,
			RecipeSHA256: identity.RecipeSHA256, RunnerID: identity.RunnerID, BootID: identity.BootID,
		},
	}, nil
}
