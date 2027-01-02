package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDelegationRequiresPriorAuthorityAndRechecksOnRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity := func(name string) (contracts.LocalReviewAuthority, ed25519.PrivateKey) {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		return contracts.LocalReviewAuthority{Principal: name, PublicKey: base64.StdEncoding.EncodeToString(pub)}, priv
	}
	owner, ownerKey := identity("owner")
	service, serviceKey := identity("service")
	observer, observerKey := identity("observer")
	reviewer := contracts.GitHubReviewer{Login: "owner", ID: 10}
	scope := contracts.Scope{ProjectID: "demo", RepositoryID: "repo", SourceID: "native"}
	repo := contracts.PublicGitHubRepository{ID: 2, Owner: "fixture", Name: "docs"}
	policy := &ReleasePolicy{Branch: "main", Strategy: "merge", IndependentReviewer: &reviewer, GitHub: &repo, LocalReviews: &owner, PolicyEditor: &owner,
		Reviews: &contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 20}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 20}}}
	c := Empty()
	c.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: policy}}
	grant := &ReviewDelegation{Review: "automatic", Merge: "ask", Directory: "docs/examples", Submitter: reviewer, PublisherBotID: 11, Observer: observer, Service: service}
	policy.Delegation = grant
	if _, err := Save(t.Context(), dir, "", c); !errors.Is(err, ErrDenied) {
		t.Fatal("self enrollment", err)
	}
	for _, actor := range []contracts.LocalReviewAuthority{owner, observer} {
		grant.Service = actor
		if c.Validate() == nil {
			t.Fatal("accepted shared identity")
		}
	}
	grant.Service = service
	policy.Delegation = nil
	_, err := Save(t.Context(), dir, "", c)
	if err != nil {
		t.Fatal(err)
	}
	apply := func() Snapshot {
		previous, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Save(t.Context(), dir, previous.Revision, c); !errors.Is(err, ErrDenied) {
			t.Fatal("unsigned grant edit", err)
		}
		edits, err := PreviewPolicyChanges(previous, c)
		if err != nil || len(edits) != 1 {
			t.Fatal(edits, err)
		}
		raw, err := base64.StdEncoding.DecodeString(edits[0].Message)
		if err != nil {
			t.Fatal(err)
		}
		s, err := SaveWithPolicyApprovals(t.Context(), dir, previous.Revision, c, []PolicyApproval{{Scope: scope, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(ownerKey, raw))}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	policy.Delegation = grant
	active := apply()
	digest := func(v string) string { return contracts.SHA256([]byte(v)) }
	a := SignedAcceptance{Observation: AcceptanceObservation{Purpose: "nwaf-independent-acceptance-v1", Revision: active.Revision, Repository: repo,
		Pull:  contracts.ReviewPullIdentity{Scope: scope, PullID: 12, PullNumber: 5, Base: digest("base"), Head: digest("head")},
		Issue: 7, Submitter: reviewer, Criteria: digest("criteria"), Report: digest("report"), Session: digest("session"), Outcome: "accepted"}}
	request := AcceptanceRequest{Revision: active.Revision, Pull: a.Observation.Pull, Issue: 7, Criteria: digest("criteria")}
	for _, wrong := range []ed25519.PrivateKey{ownerKey, serviceKey, nil} {
		if _, err := active.AttestAcceptance(request, digest("report"), wrong); err == nil {
			t.Fatal("accepted another signer")
		}
	}
	signed, err := active.AttestAcceptance(request, digest("report"), observerKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = active.CheckAcceptance(signed); err != nil {
		t.Fatal(err)
	}
	t.Run("journey grant", func(t *testing.T) { checkJourneyPolicy(t, active, request, observerKey) })
	t.Run("trial grant is exact", func(t *testing.T) {
		trial := *active.Config.Repositories[0].Release
		delegation := *trial.Delegation
		delegation.Directory = "docs/trials"
		delegation.Merge = "automatic"
		trial.Branch = github.TrialBase
		trial.Delegation = &delegation
		delegation.Trial = &TrialGrant69{Issue: request.Issue, Base: request.Pull.Base, Criteria: request.Criteria, Publisher: github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 33, InstallationID: 32, AccountID: 10}}
		snapshot := active
		snapshot.Config.Repositories = []Repository{{Scope: scope, Release: &trial}}
		if _, err := snapshot.AcceptanceTarget(request); err != nil {
			t.Fatal(err)
		}
		for _, change := range []func(*AcceptanceRequest){
			func(r *AcceptanceRequest) { r.Issue++ },
			func(r *AcceptanceRequest) { r.Criteria = digest("altered") },
			func(r *AcceptanceRequest) { r.Pull.Base = digest("advanced") },
		} {
			wrong := request
			change(&wrong)
			if _, err := snapshot.AcceptanceTarget(wrong); err == nil {
				t.Fatal("wrong trial admitted")
			}
		}
		t.Run("repair reader", func(t *testing.T) { checkRepairReader(t, snapshot, request, ownerKey, serviceKey, observerKey) })
		delegation.Trial.Publisher.AppID = trial.Reviews.Code.AppID
		if trial.valid() {
			t.Fatal("shared App")
		}
		delegation.Trial.Publisher.AppID = 33
		trial.Branch = "main"
		if trial.valid() {
			t.Fatal("main admitted")
		}
	})
	request.Revision = digest("obsolete")
	if _, err = active.AttestAcceptance(request, digest("report"), observerKey); err == nil {
		t.Fatal("stale settings")
	}
	raw, _ := json.Marshal(a.Observation)
	a.Signature = ed25519.Sign(observerKey, raw)
	proof := digest("live")
	calls := 0
	sign := func(b []byte) ([]byte, error) { calls++; return ed25519.Sign(serviceKey, b), nil }
	for _, change := range []func(*SignedAcceptance){
		func(b *SignedAcceptance) { b.Observation.Pull.Head = digest("changed") },
		func(b *SignedAcceptance) { b.Observation.Pull.Base = digest("changed") },
		func(b *SignedAcceptance) { b.Observation.Criteria = digest("other") },
		func(b *SignedAcceptance) { b.Signature = ed25519.Sign(ownerKey, raw) },
		func(b *SignedAcceptance) { b.Signature = ed25519.Sign(serviceKey, raw) },
	} {
		bad := a
		change(&bad)
		if _, err = RecordServiceDecision(t.Context(), dir, bad, proof, sign); err == nil {
			t.Fatal("accepted mismatched receipt")
		}
	}
	if calls != 0 {
		t.Fatal("signed rejected evidence")
	}
	if _, err = RecordServiceDecision(t.Context(), dir, a, proof, func([]byte) ([]byte, error) { return nil, ErrDenied }); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err = RecordServiceDecision(t.Context(), dir, a, proof, func(b []byte) ([]byte, error) { return ed25519.Sign(ownerKey, b), nil }); !errors.Is(err, ErrDenied) {
		t.Fatal("owner fallback", err)
	}
	for range 2 {
		d, err := RecordServiceDecision(t.Context(), dir, a, proof, sign)
		if err != nil || !d.ValidFor(active, a, proof) || d.ValidFor(active, a, digest("changed")) {
			t.Fatal("decision", err)
		}
	}
	if calls != 1 {
		t.Fatal("repeated signing", calls)
	}
	grant.Review = "block"
	revoked := apply()
	if _, err = RecordServiceDecision(t.Context(), dir, a, proof, sign); err == nil {
		t.Fatal("reused revoked decision")
	}
	a.Observation.Revision = revoked.Revision
	raw, _ = json.Marshal(a.Observation)
	a.Signature = ed25519.Sign(observerKey, raw)
	if _, err = RecordServiceDecision(t.Context(), dir, a, proof, sign); err == nil || calls != 1 {
		t.Fatal("revoked grant still active")
	}
}
