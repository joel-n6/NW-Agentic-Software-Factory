package providerconfig

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleasePreferencesValidation(t *testing.T) {
	for _, c := range []struct {
		name   string
		mutate func(*ReleasePolicy)
	}{
		{"malformed branch", func(p *ReleasePolicy) { p.Branch = "release//main" }},
		{"Git lock suffix", func(p *ReleasePolicy) { p.Branch = "release.lock/main" }},
		{"unknown integration strategy", func(p *ReleasePolicy) { p.Strategy = "auto" }},
		{"pilot out of bounds", func(p *ReleasePolicy) { p.PilotWindows = -1 }},
		{"missing cadence", func(p *ReleasePolicy) { p.Schedule.EveryWeeks = 0 }},
		{"invalid calendar date", func(p *ReleasePolicy) { p.Schedule.FirstDate = "2026-02-30" }},
		{"noncanonical cutoff", func(p *ReleasePolicy) { p.Schedule.Cutoff = "7:00" }},
		{"machine local zone", func(p *ReleasePolicy) { p.Schedule.TimeZone = "Local" }},
		{"unknown zone", func(p *ReleasePolicy) { p.Schedule.TimeZone = "America/Unknown" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := ReleasePolicy{Branch: "release/main", Strategy: "merge", PilotWindows: 3,
				Schedule: &PreviewSchedule{EveryWeeks: 2, FirstDate: "2026-12-11", Cutoff: "07:00", TimeZone: "America/Los_Angeles"}}
			if !p.valid() {
				t.Fatal("valid scheduled release rejected")
			}
			c.mutate(&p)
			if p.valid() {
				t.Fatal("invalid release preferences accepted")
			}
		})
	}
}

func TestReleasePolicyPinsIndependentReviewerForOwnerReadback(t *testing.T) {
	policy := ReleasePolicy{Branch: "main", Strategy: "squash",
		IndependentReviewer: &contracts.GitHubReviewer{Login: "reviewer", ID: 9007199254741093}}
	if policy.valid() {
		t.Fatal("accepted a reviewer for a policy without a repository")
	}
	policy.GitHub = &contracts.PublicGitHubRepository{Owner: "fixture", Name: "repo", ID: 501}
	if !policy.valid() {
		t.Fatal("rejected a valid reviewer pin")
	}
	if owner, err := policy.MergeOwner(github.MergeOwnerReadback{}); err != nil || owner.Reviewer != "" {
		t.Fatalf("public rule inspection unexpectedly requested authenticated reviewer access: %+v %v", owner, err)
	}
	owner, err := policy.MergeOwner(github.MergeOwnerReadback{Contributor: "author"})
	if err != nil || owner.Reviewer != policy.IndependentReviewer.Login || owner.ReviewerID != policy.IndependentReviewer.ID {
		t.Fatalf("owner checks did not use the saved reviewer: %+v %v", owner, err)
	}
	if _, err := policy.MergeOwner(github.MergeOwnerReadback{Reviewer: "different", Contributor: "author"}); err == nil {
		t.Fatal("CLI override replaced the saved reviewer")
	}
}
