package providerconfig

import (
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const journeyObserverPurpose = "nwaf-journey-observer-v1"

func (g TrialGrant69) journeyScope(p ReleasePolicy) bool {
	j := g.Journey
	d := p.Delegation
	if j == nil || !j.Active(j.Issued) || g.Repair != nil || !g.RequestReviews || !g.readerReady() ||
		p.GitHub == nil || !contracts.JourneyRepository(*p.GitHub) || p.Branch != contracts.JourneyBase || d.Directory != "tests" ||
		g.Issue != contracts.JourneyIssue || g.Criteria != contracts.JourneyCriteria || d.Submitter.ID != 197001358 || d.Submitter.Login != "joel-n6" ||
		d.Review != "automatic" || d.Merge != "automatic" {
		return false
	}
	for _, path := range p.SoloHoldPaths {
		if path == contracts.JourneyFile || strings.HasPrefix(contracts.JourneyFile, path+"/") {
			return false
		}
	}
	return true
}

// Check effective involvement separately from the editor-signed maximum scope.
func (s Snapshot) permitsJourney(scope contracts.Scope, g *contracts.JourneyGrant, now time.Time) bool {
	if !g.Active(now) {
		return false
	}
	for _, r := range s.Config.Repositories {
		if r.Scope != scope {
			continue
		}
		for _, stage := range []string{"intake", "plan", "handoff", "push", "draft", "ready", "request_reviews", "review", "merge"} {
			if choice, _ := preference(s.Config.Involvement, r.Involvement, stage); choice != "automatic" {
				return false
			}
		}
		return true
	}
	return false
}

func journeySession(r AcceptanceRequest, report string) (string, error) {
	return contracts.Digest(struct {
		Purpose string
		Request AcceptanceRequest
		Report  string
	}{journeyObserverPurpose, r, report})
}
