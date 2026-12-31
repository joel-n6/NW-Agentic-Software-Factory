package github

import (
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// readyCIRuns recovers the original CI inventory after the ready event.
// Later checks cannot authorize anything here. The review stage must still
// match them to the independently signed statement before accepting them.
func readyCIRuns(t DelegatedTarget, target Target, runs []checkRun, ready, now time.Time) ([]checkRun, error) {
	checks := delegatedChecks(t.Profiles)
	roles := [3]string{"code", "security", "policy"}
	var completed [3]*time.Time
	var statement string
	seen := make(map[uint64]bool, len(runs))
	ci := make([]checkRun, 0, len(runs))
	plan := ReviewCheckPlan{Repository: t.Repository, Pull: t.Pull, Branch: t.Branch}
outer:
	for _, r := range runs {
		if r.ID == 0 || seen[r.ID] {
			return nil, hostedHold("duplicate or missing ready check identity")
		}
		seen[r.ID] = true
		for i, c := range checks[4:] {
			if r.Name != c.Name {
				continue
			}
			digest := strings.TrimPrefix(r.ExternalID, "nwaf-review-"+roles[i]+"-")
			if !contracts.IsDigest(digest) || statement != "" && statement != digest || completed[i] != nil || len(r.PullRequests) != 1 || target.matchPull(r.PullRequests[0], false) != "" {
				return nil, hostedHold("ambiguous later review check")
			}
			expected := PlannedReviewCheck{Producer: c, Payload: reviewCheckPayload(c.Name, t.Pull.Head, roles[i], digest, "accepted")}
			check := matchReviewPublication(plan, expected, r)
			if check == nil || check.CompletedAt.Before(ready) || check.CompletedAt.After(now) {
				return nil, hostedHold("unexpected later review check")
			}
			statement = digest
			completed[i] = check.CompletedAt
			continue outer
		}
		ci = append(ci, r)
	}
	for i := 1; i < len(completed); i++ {
		if completed[i] != nil && (completed[i-1] == nil || completed[i].Before(*completed[i-1])) {
			return nil, hostedHold("unexpected review sequence")
		}
	}
	return ci, nil
}
