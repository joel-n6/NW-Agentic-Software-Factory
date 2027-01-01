package control

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestTrialSigningReadiness(t *testing.T) {
	for _, tc := range []string{"ready", "historical", "same key", "same installation", "wrong account", "wrong publisher", "publisher locked", "review locked", "missing verification", "wrong revision", "wrong scope", "changed installation", "changed key", "wrong reviewer"} {
		t.Run(tc, func(t *testing.T) {
			p := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 17, InstallationID: 7, AccountID: 1}
			r := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 18, InstallationID: 8, AccountID: 1}
			pub := appsign.Pin{AppID: p.AppID, PublicSHA256: contracts.SHA256([]byte("publisher"))}
			rev := appsign.Pin{AppID: r.AppID, PublicSHA256: contracts.SHA256([]byte("review"))}
			g := providerconfig.TrialGrant69{Publisher: p, Signing: &providerconfig.TrialSigning{Reviewer: r, PublisherKey: pub.PublicSHA256, ReviewerKey: rev.PublicSHA256}}
			switch tc {
			case "historical":
				g.Signing = nil
			case "same key":
				g.Signing.ReviewerKey = pub.PublicSHA256
			case "same installation":
				g.Signing.Reviewer.InstallationID = p.InstallationID
			case "wrong account":
				g.Signing.Reviewer.AccountID++
			case "wrong publisher":
				pub.AppID++
			}
			calls := 0
			q := providerconfig.TrialProbe{Scope: contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "local"}, Revision: contracts.SHA256([]byte("current"))}
			err := checkTrialSigners(q, g, r.AppID, pub, func(id uint64) error {
				calls++
				if id != p.AppID {
					t.Fatal("unexpected publisher")
				}
				if tc == "publisher locked" {
					return appsign.ErrUnavailable
				}
				return nil
			}, func(s *trialSignerStatus) error {
				calls++
				s.App, s.Pin, s.Verified = r, rev, q
				switch tc {
				case "missing verification":
					s.Verified = providerconfig.TrialProbe{}
				case "wrong revision":
					s.Verified.Revision = contracts.SHA256([]byte("other"))
				case "wrong scope":
					s.Verified.Scope.RepositoryID = "other"
				case "review locked":
					return appsign.ErrUnavailable
				case "changed installation":
					s.App.InstallationID++
				case "changed key":
					s.Pin.PublicSHA256 = pub.PublicSHA256
				case "wrong reviewer":
					s.Pin.AppID++
				}
				return nil
			})
			if (err == nil) != (tc == "ready") {
				t.Fatal(tc, err)
			}
			switch tc {
			case "historical", "same key", "same installation", "wrong account", "wrong publisher":
				if calls != 0 {
					t.Fatal("used an unapproved signer")
				}
			case "publisher locked":
				if calls != 1 {
					t.Fatal("continued beyond unavailable publisher")
				}
			default:
				if calls != 2 {
					t.Fatal("missing readiness check")
				}
			}
		})
	}
}
