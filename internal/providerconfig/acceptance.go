package providerconfig

import (
	"crypto/ed25519"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialGrant69 authorizes one branch, task and publisher. Ordinary automatic
// review and merge preferences alone never authorize a write.
type TrialGrant69 struct {
	Issue     uint64                       `json:"issue,string"`
	Criteria  string                       `json:"criteria_sha256"`
	Base      string                       `json:"base_sha"`
	Publisher github.AppInstallationTarget `json:"publisher"`
}

func (g TrialGrant69) valid(p ReleasePolicy) bool {
	return p.Branch == github.TrialBase && p.Strategy == "merge" && p.Delegation.Directory == "docs/trials" &&
		p.Reviews != nil && g.Publisher.SchemaVersion == contracts.Version && g.Publisher.AppID != 0 && g.Publisher.AppID != p.Reviews.Code.AppID &&
		g.Publisher.InstallationID != 0 && g.Publisher.AccountID != 0 && g.Issue != 0 && contracts.IsDigest(g.Criteria) && gitRevision.MatchString(g.Base)
}

type AcceptanceRequest struct {
	Revision string                       `json:"settings_revision"`
	Pull     contracts.ReviewPullIdentity `json:"pull"`
	Issue    uint64                       `json:"issue,string"`
	Criteria string                       `json:"criteria_sha256"`
}

func (s Snapshot) AcceptanceTarget(r AcceptanceRequest) (github.DelegatedTarget, error) {
	p, err := s.ReleasePolicy(r.Pull.Scope)
	if err != nil || !p.valid() || p.Delegation == nil || p.Delegation.Review != "automatic" || r.Pull.Validate() != nil || r.Issue == 0 ||
		r.Revision != s.Revision || !contracts.IsDigest(r.Revision) || !contracts.IsDigest(r.Criteria) {
		return github.DelegatedTarget{}, ErrDenied
	}
	d := p.Delegation
	if g := d.Trial; g != nil && (r.Issue != g.Issue || r.Pull.Base != g.Base || r.Criteria != g.Criteria) {
		return github.DelegatedTarget{}, ErrDenied
	}
	return github.DelegatedTarget{Repository: *p.GitHub, Pull: r.Pull, Branch: p.Branch, Strategy: p.Strategy, Directory: d.Directory, Criteria: r.Criteria, Submitter: d.Submitter, Issue: r.Issue, PublisherBotID: d.PublisherBotID, Profiles: *p.Reviews}, nil
}

// AttestAcceptance is called only by the independent observer after it has
// fetched the exact issue, trees and blobs. Retries yield the same receipt.
func (s Snapshot) AttestAcceptance(r AcceptanceRequest, report string, k ed25519.PrivateKey) (SignedAcceptance, error) {
	t, err := s.AcceptanceTarget(r)
	if err != nil || !contracts.IsDigest(report) || len(k) != ed25519.PrivateKeySize {
		return SignedAcceptance{}, ErrDenied
	}
	session, err := contracts.Digest(struct {
		Purpose string
		Request AcceptanceRequest
		Report  string
	}{"nwaf-markdown-observer-v1", r, report})
	if err != nil {
		return SignedAcceptance{}, err
	}
	o := AcceptanceObservation{Purpose: "nwaf-independent-acceptance-v1", Revision: r.Revision, Repository: t.Repository, Pull: r.Pull, Issue: r.Issue, Submitter: t.Submitter, Criteria: r.Criteria, Report: report, Session: session, Outcome: "accepted"}
	raw, err := json.Marshal(o)
	if err != nil {
		return SignedAcceptance{}, err
	}
	receipt := SignedAcceptance{Observation: o, Signature: ed25519.Sign(k, raw)}
	if _, err = s.CheckAcceptance(receipt); err != nil {
		return SignedAcceptance{}, err
	}
	return receipt, nil
}
