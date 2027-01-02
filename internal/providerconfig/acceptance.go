package providerconfig

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialProbe selects the signed policy for a read-only installation check.
// The service derives all GitHub destinations from its own settings.
type TrialProbe struct {
	Scope    contracts.Scope `json:"scope"`
	Revision string          `json:"settings_revision"`
}

func (s Snapshot) TrialProbePolicy(q TrialProbe, now time.Time) (ReleasePolicy, error) {
	p, err := s.ReleasePolicy(q.Scope)
	if err != nil || q.Scope.Validate() != nil || !contracts.IsDigest(q.Revision) || q.Revision != s.Revision ||
		!p.valid() || p.Delegation == nil || p.Delegation.Review != "automatic" ||
		p.Delegation.Trial == nil || !p.Delegation.Trial.readerReady() {
		return ReleasePolicy{}, ErrDenied
	}
	if j := p.Delegation.Trial.Journey; j != nil && !s.permitsJourney(q.Scope, j, now) {
		return ReleasePolicy{}, ErrDenied
	}
	if r := p.Delegation.Trial.Repair; r != nil {
		if contracts.ValidateEpoch(r.EpochID, r.IssuedAt, r.ExpiresAt, now.UTC()) != nil || !s.permitsRepair(q.Scope) {
			return ReleasePolicy{}, ErrDenied
		}
	} else if p.Delegation.Merge != "automatic" {
		return ReleasePolicy{}, ErrDenied
	}
	return p, nil
}

// TrialGrant69 authorizes one branch, task and publisher. Ordinary automatic
// review and merge preferences alone never authorize a write.
type TrialGrant69 struct {
	Journey        *contracts.JourneyGrant      `json:"journey,omitempty"`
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
	if g.Journey != nil {
		b, err := github.InstalledReader()
		if err != nil || !b.Journey || !g.Journey.Active(time.Now()) {
			return ctx, nil, ErrDenied
		}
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
	scope := (g.Journey == nil && (g.Repair == nil || g.readerReady() && g.Repair.valid()) && p.Branch == github.TrialBase && p.Delegation.Directory == "docs/trials") || g.journeyScope(p)
	return scope && p.Strategy == "merge" &&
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
	var journey *contracts.JourneyGrant
	if d.Trial != nil {
		journey = d.Trial.Journey
	}
	if journey != nil && !s.permitsJourney(r.Pull.Scope, journey, time.Now()) {
		return github.DelegatedTarget{}, ErrDenied
	}
	return github.DelegatedTarget{Journey: journey, Repository: *p.GitHub, Pull: r.Pull, Branch: p.Branch, Strategy: p.Strategy, Directory: d.Directory, Criteria: r.Criteria, Submitter: d.Submitter, Issue: r.Issue, PublisherBotID: d.PublisherBotID, Profiles: *p.Reviews}, nil
}

const repairObserverPurpose = "nwaf-independent-percent-v1"

// ObserverTask selects only the repair contract pinned by the policy editor.
// Empty means the existing Markdown observer. Never fall back on an invalid grant.
func (s Snapshot) ObserverTask(r AcceptanceRequest, now time.Time) (string, error) {
	if _, err := s.AcceptanceTarget(r); err != nil {
		return "", err
	}
	p, err := s.ReleasePolicy(r.Pull.Scope)
	if err != nil || p.Delegation == nil {
		return "", ErrDenied
	}
	g := p.Delegation.Trial
	if g == nil || g.Repair == nil {
		return "", nil
	}
	a := g.Repair
	task, _, err := contracts.RepairTrialInputs()
	pin, digestErr := contracts.Digest(task)
	if err != nil || digestErr != nil || pin != a.TaskSHA256 || task.File != a.File || !g.RequestReviews ||
		contracts.ValidateEpoch(a.EpochID, a.IssuedAt, a.ExpiresAt, now.UTC()) != nil || s.Config.Validate() != nil || !s.permitsRepair(r.Pull.Scope) {
		return "", ErrDenied
	}
	for _, path := range p.SoloHoldPaths {
		if path == a.File || strings.HasPrefix(a.File, path+"/") {
			return "", ErrDenied
		}
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope == r.Pull.Scope {
			for _, stage := range []string{"ready", "review"} {
				if choice, _ := preference(s.Config.Involvement, repo.Involvement, stage); choice != "automatic" {
					return "", ErrDenied
				}
			}
			return pin, nil
		}
	}
	return "", ErrDenied
}

func repairSession(r AcceptanceRequest, report, task string) (string, error) {
	return contracts.Digest(struct {
		Purpose      string
		Request      AcceptanceRequest
		Report, Task string
	}{repairObserverPurpose, r, report, task})
}

// AttestAcceptance is called only by the independent observer after it has
// fetched the exact issue, trees and blobs. Retries yield the same receipt.
func (s Snapshot) AttestAcceptance(r AcceptanceRequest, report string, k ed25519.PrivateKey) (SignedAcceptance, error) {
	t, err := s.AcceptanceTarget(r)
	if err != nil || !contracts.IsDigest(report) || len(k) != ed25519.PrivateKeySize {
		return SignedAcceptance{}, ErrDenied
	}
	task, err := s.ObserverTask(r, time.Now())
	if err != nil {
		return SignedAcceptance{}, err
	}
	purpose := "nwaf-independent-acceptance-v1"
	var session string
	if t.Journey != nil {
		purpose = journeyObserverPurpose
		session, err = journeySession(r, report)
	} else if task != "" {
		purpose = repairObserverPurpose
		session, err = repairSession(r, report, task)
	} else {
		session, err = contracts.Digest(struct {
			Purpose string
			Request AcceptanceRequest
			Report  string
		}{"nwaf-markdown-observer-v1", r, report})
	}
	if err != nil {
		return SignedAcceptance{}, err
	}
	o := AcceptanceObservation{Purpose: purpose, Revision: r.Revision, Repository: t.Repository, Pull: r.Pull, Issue: r.Issue, Submitter: t.Submitter, Criteria: r.Criteria, Report: report, Session: session, Outcome: "accepted"}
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

// AcceptedReviewTarget derives the review scope only from the current policy
// and the independently signed observation. A pending request cannot select
// the Python review path.
func (s Snapshot) AcceptedReviewTarget(a SignedAcceptance) (github.DelegatedTarget, error) {
	var empty github.DelegatedTarget
	p, err := s.CheckAcceptance(a)
	if err != nil {
		return empty, err
	}
	o := a.Observation
	target, err := s.AcceptanceTarget(AcceptanceRequest{Revision: o.Revision, Pull: o.Pull, Issue: o.Issue, Criteria: o.Criteria})
	if err != nil {
		return empty, err
	}
	if g := p.Delegation.Trial; g != nil && g.Repair != nil {
		r := g.Repair
		target.Repair = &github.AcceptedRepair{Task: r.TaskSHA256, Report: o.Report, Publisher: g.Publisher, Epoch: r.EpochID, IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt, Check: r.Check,
			StatementFor: func(proof string) (string, error) {
				statement, err := delegatedStatement(p, a, proof)
				if err != nil {
					return "", err
				}
				return contracts.Digest(statement)
			}}
	}
	return target, nil
}

// RepairPublicationTarget requires an explicit automatic merge route as
// well as the independent review decision. A signed private observation
// alone never moves a repository out of an operator hold.
func (s Snapshot) RepairPublicationTarget(a SignedAcceptance) (github.DelegatedTarget, error) {
	var empty github.DelegatedTarget
	t, err := s.AcceptedReviewTarget(a)
	if err != nil || t.Repair == nil {
		return empty, ErrDenied
	}
	p, err := s.ReleasePolicy(t.Pull.Scope)
	if err != nil || p.Delegation == nil || p.Delegation.Merge != "automatic" {
		return empty, ErrDenied
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope != t.Pull.Scope {
			continue
		}
		for _, stage := range []string{"request_reviews", "merge"} {
			if choice, _ := preference(s.Config.Involvement, repo.Involvement, stage); choice != "automatic" {
				return empty, ErrDenied
			}
		}
		return t, nil
	}
	return empty, ErrDenied
}
