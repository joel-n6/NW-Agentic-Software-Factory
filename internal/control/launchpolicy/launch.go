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

// Inspect builds policy facts from a verified profile and measured runner.
func Inspect(request contracts.LaunchRequest, manifest profiles.Manifest, identity lima.Identity, now time.Time) (policy.Facts, error) {
	in, err := request.Invocation()
	if err != nil {
		return policy.Facts{}, err
	}
	if request.Kind != contracts.KindCodexSmoke || request.Prepared == nil ||
		request.PolicySHA256 != policy.Digest() || manifest.PolicySHA256 != request.PolicySHA256 ||
		manifest.Launch != request.Ref || manifest.Digest != request.Prepared.ManifestSHA256 ||
		manifest.SubjectRevision != request.Prepared.SubjectRevision || manifest.MCPRoute != profiles.MCPDisabled ||
		identity.RunnerID != request.RunnerID || identity.BootID != request.BootID ||
		identity.NativeProfileSHA256 != lima.NativeProfileFor(identity.SyntheticGateway) || request.ProfileSHA256 != identity.NativeProfileSHA256 {
		return policy.Facts{}, contracts.Reject(contracts.CodeConflict, "managed request differs from the verified profile, policy or runner")
	}

	// This is the effective fixed recipe selected above. The native profile's
	// declared HTTPS provider and the role's write intent confer no authority.
	effect := policy.FixtureEffect()
	if identity.SyntheticGateway {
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
