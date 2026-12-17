package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type PolicyApproval struct {
	Scope     contracts.Scope `json:"scope"`
	Signature string          `json:"signature"`
}

type PolicyChange struct {
	SchemaVersion int             `json:"schema_version"`
	Purpose       string          `json:"purpose"`
	Scope         contracts.Scope `json:"scope"`
	Revision      string          `json:"settings_revision"`
	Previous      string          `json:"previous_policy_sha256"`
	Next          string          `json:"next_policy_sha256"`
}

type PolicyChangePreview struct {
	Change    PolicyChange `json:"change"`
	Principal string       `json:"principal"`
	Message   string       `json:"message_base64"`
}

type policyChangeRequirement struct {
	preview   PolicyChangePreview
	authority contracts.LocalReviewAuthority
	raw       []byte
}

// PreviewPolicyChanges reports only changes that require authorization from
// the previous policy. The store recomputes the same bytes under its lock.
func PreviewPolicyChanges(previous Snapshot, next Config) ([]PolicyChangePreview, error) {
	if err := next.Validate(); err != nil {
		return nil, err
	}
	changes, err := policyChanges(previous, next)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyChangePreview, 0, len(changes))
	for _, change := range changes {
		out = append(out, change.preview)
	}
	return out, nil
}

func policyChanges(previous Snapshot, next Config) ([]policyChangeRequirement, error) {
	// An initial settings import cannot enroll its own service authority.
	for _, repo := range next.Repositories {
		if repo.Release == nil || repo.Release.Delegation == nil {
			continue
		}
		old, err := previous.ReleasePolicy(repo.Scope)
		if err != nil || old.PolicyEditor == nil || *old.PolicyEditor != *repo.Release.PolicyEditor || old.GitHub == nil || *old.GitHub != *repo.Release.GitHub || old.Branch != repo.Release.Branch {
			return nil, ErrDenied
		}
	}
	nextRelease := make(map[contracts.Scope]*ReleasePolicy, len(next.Repositories))
	for _, repo := range next.Repositories {
		nextRelease[repo.Scope] = repo.Release
	}
	var out []policyChangeRequirement
	for _, repo := range previous.Config.Repositories {
		if repo.Release == nil || repo.Release.PolicyEditor == nil {
			continue
		}
		before, err := contracts.Digest(repo.Release)
		if err != nil {
			return nil, err
		}
		after, err := contracts.Digest(nextRelease[repo.Scope])
		if err != nil {
			return nil, err
		}
		if before == after {
			continue
		}
		authority := *repo.Release.PolicyEditor
		change := PolicyChange{SchemaVersion: contracts.Version, Purpose: "nwaf-release-policy-change",
			Scope: repo.Scope, Revision: previous.Revision, Previous: before, Next: after}
		raw, err := json.Marshal(change)
		if err != nil {
			return nil, err
		}
		out = append(out, policyChangeRequirement{authority: authority, raw: raw, preview: PolicyChangePreview{
			Change: change, Principal: authority.Principal, Message: base64.StdEncoding.EncodeToString(raw),
		}})
	}
	return out, nil
}

func verifyPolicyChanges(previous Snapshot, next Config, approvals []PolicyApproval) error {
	required, err := policyChanges(previous, next)
	if err != nil {
		return err
	}
	if len(required) != len(approvals) {
		return ErrDenied
	}
	byScope := make(map[contracts.Scope]string, len(approvals))
	for _, approval := range approvals {
		if _, exists := byScope[approval.Scope]; exists {
			return ErrDenied
		}
		byScope[approval.Scope] = approval.Signature
	}
	for _, need := range required {
		if !verifyReleaseSignature(need.authority, need.raw, byScope[need.preview.Change.Scope]) {
			return ErrDenied
		}
	}
	return nil
}

func verifyReleaseSignature(authority contracts.LocalReviewAuthority, message []byte, signature string) bool {
	rawSignature, err := base64.StdEncoding.Strict().DecodeString(signature)
	key, keyErr := base64.StdEncoding.Strict().DecodeString(authority.PublicKey)
	return err == nil && keyErr == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, message, rawSignature)
}
