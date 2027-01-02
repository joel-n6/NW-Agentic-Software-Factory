package providerconfig

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewDelegation is signed under the previous editor through the release
// policy change protocol. Preview settings never grant authority.
type ReviewDelegation struct {
	Trial          *TrialGrant69                  `json:"isolated_trial,omitempty"`
	Review         string                         `json:"review"`
	Merge          string                         `json:"merge"`
	Submitter      contracts.GitHubReviewer       `json:"submitter"`
	PublisherBotID uint64                         `json:"publisher_bot_id,string"`
	Directory      string                         `json:"directory"`
	Observer       contracts.LocalReviewAuthority `json:"acceptance_observer"`
	Service        contracts.LocalReviewAuthority `json:"review_service"`
}

func (p ReleasePolicy) validDelegation() bool {
	d := p.Delegation
	if d == nil {
		return true
	}
	if d.Trial != nil && !d.Trial.valid(p) {
		return false
	}
	validChoice := func(v string) bool { return v == "automatic" || v == "ask" || v == "block" }
	if !validChoice(d.Review) || !validChoice(d.Merge) || p.GitHub == nil || p.PolicyEditor == nil || p.LocalReviews == nil || p.Reviews == nil ||
		!p.Reviews.Solo || p.Reviews.Code.Name != "Codex code review" || p.Reviews.Security.Name != "Codex Security" ||
		d.Submitter.Validate() != nil || d.PublisherBotID == 0 || d.PublisherBotID == d.Submitter.ID ||
		!contracts.ValidProposalPath(d.Directory) || (!strings.HasPrefix(d.Directory, "docs/") && (d.Trial == nil || d.Trial.Journey == nil)) ||
		d.Observer.Validate() != nil || d.Service.Validate() != nil {
		return false
	}
	for _, a := range []*contracts.LocalReviewAuthority{p.PolicyEditor, p.LocalReviews, p.CandidateSelector, p.ReleasePublisher, &d.Observer} {
		if a == nil {
			continue
		}
		if a.Principal == d.Service.Principal || a.PublicKey == d.Service.PublicKey {
			return false
		}
		if a != &d.Observer && (a.Principal == d.Observer.Principal || a.PublicKey == d.Observer.PublicKey) {
			return false
		}
	}
	return true
}

// AcceptanceObservation is produced by the independent read-only acceptance
// service. It is not an instruction from the builder or an issue comment.
type AcceptanceObservation struct {
	Purpose    string                           `json:"purpose"`
	Revision   string                           `json:"settings_revision"`
	Repository contracts.PublicGitHubRepository `json:"repository"`
	Pull       contracts.ReviewPullIdentity     `json:"pull"`
	Issue      uint64                           `json:"issue,string"`
	Submitter  contracts.GitHubReviewer         `json:"submitter"`
	Criteria   string                           `json:"criteria_sha256"`
	Report     string                           `json:"report_sha256"`
	Session    string                           `json:"review_session_sha256"`
	Outcome    string                           `json:"outcome"`
}

type SignedAcceptance struct {
	Observation AcceptanceObservation `json:"observation"`
	Signature   []byte                `json:"signature"`
}

func signedBy(who contracts.LocalReviewAuthority, v any, signature []byte) bool {
	key, err := base64.StdEncoding.Strict().DecodeString(who.PublicKey)
	raw, e := json.Marshal(v)
	return err == nil && e == nil && who.Validate() == nil && ed25519.Verify(key, raw, signature)
}

func (s Snapshot) CheckAcceptance(a SignedAcceptance) (ReleasePolicy, error) {
	o := a.Observation
	request := AcceptanceRequest{Revision: o.Revision, Pull: o.Pull, Issue: o.Issue, Criteria: o.Criteria}
	task, err := s.ObserverTask(request, time.Now())
	if err != nil {
		return ReleasePolicy{}, ErrDenied
	}
	purpose := "nwaf-independent-acceptance-v1"
	target, e := s.AcceptanceTarget(request)
	if e != nil {
		return ReleasePolicy{}, ErrDenied
	}
	if target.Journey != nil {
		purpose = journeyObserverPurpose
		session, err := journeySession(request, o.Report)
		if err != nil || session != o.Session {
			return ReleasePolicy{}, ErrDenied
		}
	} else if task != "" {
		purpose = repairObserverPurpose
		session, err := repairSession(request, o.Report, task)
		if err != nil || session != o.Session {
			return ReleasePolicy{}, ErrDenied
		}
	}
	p, err := s.ReleasePolicy(o.Pull.Scope)
	if err != nil || !p.valid() || p.Delegation == nil || p.Delegation.Review != "automatic" || !contracts.IsDigest(s.Revision) || o.Revision != s.Revision ||
		o.Purpose != purpose || o.Repository != *p.GitHub || o.Pull.Validate() != nil ||
		o.Submitter != p.Delegation.Submitter || o.Issue == 0 || o.Outcome != "accepted" ||
		!contracts.IsDigest(o.Criteria) || !contracts.IsDigest(o.Session) || !contracts.IsDigest(o.Report) ||
		!signedBy(p.Delegation.Observer, o, a.Signature) {
		return ReleasePolicy{}, ErrDenied
	}
	return p, nil
}

// DelegatedStatement binds immutable results, not the current check list.
// Publishing a check must not change the digest needed for its siblings.
type DelegatedStatement struct {
	Purpose    string                `json:"purpose"`
	Principal  string                `json:"service_principal"`
	Acceptance AcceptanceObservation `json:"acceptance"`
	Grant      string                `json:"policy_sha256"`
	Evidence   string                `json:"hosted_reviews_and_ci_sha256"`
}

type ServiceDecision struct {
	Statement DelegatedStatement `json:"statement"`
	Signature []byte             `json:"signature"`
}

func delegatedStatement(p ReleasePolicy, a SignedAcceptance, evidence string) (DelegatedStatement, error) {
	if p.Delegation == nil || !contracts.IsDigest(evidence) {
		return DelegatedStatement{}, ErrDenied
	}
	pin, err := contracts.Digest(p)
	if err != nil {
		return DelegatedStatement{}, err
	}
	return DelegatedStatement{"nwaf-delegated-review-v1", p.Delegation.Service.Principal, a.Observation, pin, evidence}, nil
}

func (d ServiceDecision) ValidFor(s Snapshot, a SignedAcceptance, evidence string) bool {
	p, err := s.CheckAcceptance(a)
	if err != nil || !contracts.IsDigest(evidence) {
		return false
	}
	want, err := delegatedStatement(p, a, evidence)
	return err == nil && d.Statement == want &&
		signedBy(p.Delegation.Service, d.Statement, d.Signature)
}

// RecordServiceDecision serializes revocation with signing. The trusted service
// supplies the evidence from its own observation, never a caller's verdict.
func RecordServiceDecision(ctx context.Context, directory string, a SignedAcceptance, evidence string, sign func([]byte) ([]byte, error)) (ServiceDecision, error) {
	var empty ServiceDecision
	if sign == nil || !contracts.IsDigest(evidence) {
		return empty, ErrInvalid
	}
	root, err := openRoot(directory)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return empty, err
	}
	defer lock.Close()
	s, err := load(root)
	if err != nil {
		return empty, err
	}
	p, err := s.CheckAcceptance(a)
	if err != nil {
		return empty, err
	}
	statement, err := delegatedStatement(p, a, evidence)
	if err != nil {
		return empty, err
	}
	key, err := contracts.Digest(statement)
	if err != nil {
		return empty, err
	}
	name := "delegated-review-" + key + ".json"
	if _, err = root.Lstat(name); err == nil {
		record, e := readLocalReview(root, name)
		if e != nil || record == nil {
			return empty, ErrConflict
		}
		d := ServiceDecision{statement, record.Signature}
		raw, _ := json.Marshal(statement)
		if string(record.Raw) != string(raw) || !d.ValidFor(s, a, evidence) {
			return empty, ErrConflict
		}
		return d, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	raw, err := json.Marshal(statement)
	if err != nil {
		return empty, err
	}
	sig, err := sign(raw)
	if err != nil {
		return empty, err
	}
	d := ServiceDecision{statement, sig}
	if !d.ValidFor(s, a, evidence) {
		return empty, ErrDenied
	}
	data, err := json.Marshal(localReviewRecord{Raw: raw, Signature: sig})
	if err != nil {
		return empty, err
	}
	if err = writePrivate(ctx, root, name, data); err != nil {
		return empty, err
	}
	return d, nil
}
