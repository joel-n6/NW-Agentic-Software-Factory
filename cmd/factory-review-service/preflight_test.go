package main

import (
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestTrialPreflightRejectsInvalidSelectors(t *testing.T) {
	for _, raw := range []string{"", "{}", "{", strings.Repeat(" ", 4097), `{"scope":{},"settings_revision":"other"}`, `{"url":"https://example.invalid"}`} {
		if result, err := trialPreflight(t.Context(), strings.NewReader(raw)); err != errHold || result != nil {
			t.Fatal("invalid selector reached service")
		}
	}
}

func TestTrialPreflightRequiresEnrolledRoles(t *testing.T) {
	repo := contracts.PublicGitHubRepository{ID: 12, Owner: "fixture", Name: "factory"}
	reader := github.ServiceReader{App: github.AppInstallationTarget{AppID: 1}, PublicSHA256: contracts.SHA256([]byte("reader"))}
	review := github.AppInstallationTarget{AppID: 2, InstallationID: 17, AccountID: 93}
	signing := &providerconfig.TrialSigning{Reader: &reader, Reviewer: review, ReviewerKey: contracts.SHA256([]byte("review"))}
	g := &providerconfig.TrialGrant69{Signing: signing, Issue: 42}
	p := providerconfig.ReleasePolicy{GitHub: &repo, Delegation: &providerconfig.ReviewDelegation{Trial: g}}
	for _, name := range []string{"current", "repair", "missing file", "wrong issue", "wrong repository", "wrong reader", "wrong installation", "missing signer", "wrong signer", "wrong pin"} {
		t.Run(name, func(t *testing.T) {
			b := github.ReaderBinding{Repository: repo, Issue: g.Issue, Reader: reader}
			i := installation{App: review, Signer: &appsign.Pin{AppID: review.AppID, PublicSHA256: signing.ReviewerKey}}
			g.Repair = nil
			switch name {
			case "repair", "missing file":
				g.Repair = &providerconfig.TrialRepairScope{File: contracts.RepairTrialFile}
				if name == "repair" {
					b.RepairFile = contracts.RepairTrialFile
				}
			case "wrong issue":
				b.Issue++
			case "wrong repository":
				b.Repository.ID++
			case "wrong reader":
				b.Reader.BinarySHA256 = contracts.SHA256([]byte("other"))
			case "wrong installation":
				i.App.InstallationID++
			case "missing signer":
				i.Signer = nil
			case "wrong signer":
				i.Signer.AppID++
			case "wrong pin":
				i.Signer.PublicSHA256 = reader.PublicSHA256
			}
			if matchesTrialInstallation(p, i, b) != (name == "current" || name == "repair") {
				t.Fatal("incorrect role binding")
			}
		})
	}
}
