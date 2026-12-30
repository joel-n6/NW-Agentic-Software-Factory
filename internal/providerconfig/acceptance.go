package providerconfig

import (
	"context"
	"crypto/ed25519"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialGrant69 authorizes one branch, task and publisher. Ordinary automatic
// review and merge preferences alone never authorize a write.
type TrialGrant69 struct {
	Repair         *TrialRepairScope            `json:"repair,omitempty"`
	RequestReviews bool                         `json:"request_reviews,omitempty"`
	Signing        *TrialSigning                `json:"signing,omitempty"`
	Issue          uint64                       `json:"issue,string"`
	Criteria       string                       `json:"criteria_sha256"`
	Base           string                       `json:"base_sha"`
	Publisher      github.AppInstallationTarget `json:"publisher"`
}

// TrialSigning binds the writer identities and independent evidence reader to
// the editor-approved grant. Historical records without pins remain readable.
type TrialSigning struct {
	Reader       *github.ServiceReader        `json:"reader,omitempty"`
	Reviewer     github.AppInstallationTarget `json:"reviewer"`
	PublisherKey string                       `json:"publisher_public_sha256"`
	ReviewerKey  string                       `json:"reviewer_public_sha256"`
}

func (g TrialGrant69) SigningReady(reviewID uint64) bool {
	s := g.Signing
	return s != nil && reviewID != 0 && s.Reviewer.SchemaVersion == contracts.Version &&
		s.Reviewer.AppID == reviewID && reviewID != g.Publisher.AppID &&
		s.Reviewer.InstallationID != 0 && s.Reviewer.InstallationID != g.Publisher.InstallationID &&
		s.Reviewer.AccountID != 0 && s.Reviewer.AccountID == g.Publisher.AccountID &&
		contracts.IsDigest(s.PublisherKey) && contracts.IsDigest(s.ReviewerKey) && s.PublisherKey != s.ReviewerKey
}

// A nil grant is the supervised profile. A legacy trial grant remains
// inspectable but must never fall through to a desktop credential.
func (g *TrialGrant69) OpenReader(ctx context.Context, repo contracts.PublicGitHubRepository, cli, digest string) (context.Context, func() error, error) {
	if g == nil {
		next, done, err := github.WithReviewCLI(ctx, repo, cli, digest)
		if err != nil {
			return ctx, nil, err
		}
		return next, func() error { done(); return nil }, nil
	}
	if !g.readerReady() {
		return ctx, nil, ErrDenied
	}
	return github.WithServiceReader(ctx, repo, g.Issue, *g.Signing.Reader)
}

func (g TrialGrant69) readerReady() bool {
	s := g.Signing
	if s == nil || s.Reader == nil || !g.SigningReady(s.Reviewer.AppID) {
		return false
	}
	r := s.Reader
	a := r.App
	return a.SchemaVersion == contracts.Version && a.AccountID == g.Publisher.AccountID &&
		a.AppID != 0 && a.AppID != s.Reviewer.AppID && a.AppID != g.Publisher.AppID &&
		a.InstallationID != 0 && a.InstallationID != s.Reviewer.InstallationID && a.InstallationID != g.Publisher.InstallationID &&
		contracts.IsDigest(r.PublicSHA256) && r.PublicSHA256 != s.PublisherKey && r.PublicSHA256 != s.ReviewerKey && contracts.IsDigest(r.BinarySHA256)
}

func (g TrialGrant69) valid(p ReleasePolicy) bool {
	return (g.Repair == nil || g.readerReady() && g.Repair.valid()) && p.Branch == github.TrialBase && p.Strategy == "merge" && p.Delegation.Directory == "docs/trials" &&
		p.Reviews != nil && (g.Signing == nil || (g.SigningReady(p.Reviews.Code.AppID) && (g.Signing.Reader == nil || g.readerReady()))) && g.Publisher.SchemaVersion == contracts.Version && g.Publisher.AppID != 0 && g.Publisher.AppID != p.Reviews.Code.AppID &&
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
