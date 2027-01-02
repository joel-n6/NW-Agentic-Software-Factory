package providerconfig

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkJourneyPolicy(t *testing.T, saved Snapshot, request AcceptanceRequest, observer ed25519.PrivateKey) {
	now := time.Now().UTC().Truncate(time.Second)
	digest := func(v string) string { return contracts.SHA256([]byte(v)) }
	app := func(id uint64) github.AppInstallationTarget {
		return github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: id, InstallationID: id + 100, AccountID: 10}
	}
	p := *saved.Config.Repositories[0].Release
	d := *p.Delegation
	p.Branch = contracts.JourneyBase
	p.GitHub = &contracts.PublicGitHubRepository{ID: 1493571361, Owner: "joel-n6", Name: "NW-Agentic-Software-Factory"}
	p.Delegation = &d
	d.Submitter = contracts.GitHubReviewer{ID: 197001358, Login: "joel-n6"}
	d.Directory = "tests"
	d.Merge = "automatic"
	j := &contracts.JourneyGrant{Epoch: "journey-156", Issued: now, Expires: now.Add(24 * time.Hour), Operator: 501, Admission: digest("manifest")}
	d.Trial = &TrialGrant69{Journey: j, Issue: 156, Criteria: contracts.JourneyCriteria, Base: request.Pull.Base, RequestReviews: true, Publisher: app(1),
		Signing: &TrialSigning{Reviewer: app(p.Reviews.Code.AppID), PublisherKey: digest("pub"), ReviewerKey: digest("review"), Reader: &github.ServiceReader{App: app(2), BinarySHA256: digest("bin"), PublicSHA256: digest("read")}}}
	saved.Config.Repositories = append([]Repository(nil), saved.Config.Repositories...)
	saved.Config.Repositories[0].Release = &p
	saved.Config.Involvement = Involvement{}
	for _, stage := range []string{"intake", "plan", "handoff", "push", "draft", "ready", "request_reviews", "review", "merge"} {
		saved.Config.Involvement[stage] = "automatic"
	}
	request.Issue, request.Criteria = 156, contracts.JourneyCriteria
	q := TrialProbe{Scope: request.Pull.Scope, Revision: saved.Revision}
	if _, e := saved.TrialProbePolicy(q, now); e != nil {
		t.Fatal(e)
	}
	signed, e := saved.AttestAcceptance(request, digest("report"), observer)
	if e != nil || signed.Observation.Purpose != journeyObserverPurpose {
		t.Fatal(e)
	}
	if target, e := saved.AcceptedReviewTarget(signed); e != nil || target.Journey == nil {
		t.Fatal(e)
	}
	if _, e := saved.TrialProbePolicy(q, j.Expires); e == nil {
		t.Fatal("expiry")
	}
	for _, name := range []string{"approval", "hold", "branch", "issue", "repair", "criteria", "reader", "repository", "duration", "requests", "author", "grant"} {
		t.Run(name, func(t *testing.T) {
			snap := saved
			snap.Config.Repositories = append([]Repository(nil), saved.Config.Repositories...)
			policy, delegate, trial, grant := p, d, *d.Trial, *j
			snap.Config.Repositories[0].Release = &policy
			policy.Delegation = &delegate
			delegate.Trial = &trial
			trial.Journey = &grant
			switch name {
			case "approval":
				snap.Config.Repositories[0].Involvement = Involvement{"push": "ask"}
			case "hold":
				policy.SoloHoldPaths = []string{"tests"}
			case "branch":
				policy.Branch = github.TrialBase
			case "issue":
				trial.Issue++
			case "repair":
				trial.Repair = &TrialRepairScope{}
			case "criteria":
				trial.Criteria = digest("other")
			case "reader":
				trial.Signing = nil
			case "repository":
				policy.GitHub = nil
			case "duration":
				grant.Expires = grant.Expires.Add(time.Second)
			case "requests":
				trial.RequestReviews = false
			case "author":
				delegate.Submitter.ID++
			case "grant":
				trial.Journey = nil
			}
			if _, e := snap.TrialProbePolicy(q, now); e == nil {
				t.Fatal("accepted changed scope")
			}
			if _, e := snap.AcceptedReviewTarget(signed); e == nil {
				t.Fatal("accepted stale observation")
			}
		})
	}
}
