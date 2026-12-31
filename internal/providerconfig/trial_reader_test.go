package providerconfig

import (
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestTrialReaderSeparation(t *testing.T) {
	app := func(id uint64) github.AppInstallationTarget {
		return github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: id, InstallationID: id + 10, AccountID: 1}
	}
	key := func(s string) string { return contracts.SHA256([]byte(s)) }
	for _, tc := range []string{"separate", "legacy", "same publisher", "same reviewer", "same installation", "wrong account", "missing binary", "shared publisher key", "shared review key"} {
		t.Run(tc, func(t *testing.T) {
			r := &github.ServiceReader{App: app(3), BinarySHA256: key("executable"), PublicSHA256: key("reader")}
			g := TrialGrant69{Publisher: app(1), Signing: &TrialSigning{Reviewer: app(2), Reader: r, ReviewerKey: key("reviewer"), PublisherKey: key("publisher")}}
			switch tc {
			case "legacy":
				g.Signing.Reader = nil
			case "same publisher":
				r.App.AppID = 1
			case "same reviewer":
				r.App.AppID = 2
			case "same installation":
				r.App.InstallationID = 12
			case "wrong account":
				r.App.AccountID = 2
			case "missing binary":
				r.BinarySHA256 = ""
			case "shared publisher key":
				r.PublicSHA256 = g.Signing.PublisherKey
			case "shared review key":
				r.PublicSHA256 = g.Signing.ReviewerKey
			}
			if g.readerReady() != (tc == "separate") {
				t.Fatal("unexpected readiness")
			}
			if tc != "separate" {
				if _, done, err := g.OpenReader(t.Context(), contracts.PublicGitHubRepository{}, "", ""); err != ErrDenied || done != nil {
					t.Fatal("historical or invalid binding reached transport")
				}
			}
		})
	}
}

func checkTrialProbe(t *testing.T, s Snapshot, scope contracts.Scope, now time.Time) {
	t.Helper()
	q := TrialProbe{Scope: scope, Revision: s.Revision}
	policy := *s.Config.Repositories[0].Release
	d := *policy.Delegation
	trial := *d.Trial
	signing := *trial.Signing
	trial.Signing, d.Trial, policy.Delegation = &signing, &trial, &d
	s.Config.Repositories = append([]Repository(nil), s.Config.Repositories...)
	s.Config.Repositories[0].Release = &policy
	if p, err := s.TrialProbePolicy(q, now); err != nil || p.Delegation.Trial.Issue != trial.Issue {
		t.Fatal("repair policy unavailable", err)
	}
	denied := func(selector TrialProbe, at time.Time) {
		t.Helper()
		if _, err := s.TrialProbePolicy(selector, at); err == nil {
			t.Fatal("invalid preflight accepted")
		}
	}
	denied(q, trial.Repair.ExpiresAt)
	other := q
	other.Revision = contracts.SHA256([]byte("different"))
	denied(other, now)
	other = q
	other.Scope.RepositoryID = "elsewhere"
	denied(other, now)
	trial.Repair = nil
	if _, err := s.TrialProbePolicy(q, now); err != nil {
		t.Fatal("documentation policy unavailable", err)
	}
	d.Merge = "ask"
	denied(q, now)
	d.Merge, d.Review = "automatic", "block"
	denied(q, now)
	d.Review = "automatic"
	signing.Reader = nil
	denied(q, now)
}
