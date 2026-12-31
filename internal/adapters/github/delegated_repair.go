package github

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ObserveDelegatedRepair only accepts the independent reader. A check hold,
// operator-selected check ID, or comment cannot substitute for this observation.
func ObserveDelegatedRepair(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, publication string) (contracts.DraftRepairFeedback, error) {
	result, err := ObserveDraftCI(ctx, t, e, publication)
	return result.failureOnly(err)
}

// DraftCI is a read-only observation. Green CI permits review to start, never merge.
type DraftCI struct {
	Pull              contracts.ReviewPullIdentity  `json:"pull"`
	PublicationSHA256 string                        `json:"publication_sha256"`
	ChecksSHA256      string                        `json:"checks_sha256"`
	Failure           contracts.DraftRepairFeedback `json:"failure"`
}

func (d DraftCI) failureOnly(err error) (contracts.DraftRepairFeedback, error) {
	if err != nil {
		return contracts.DraftRepairFeedback{}, err
	}
	if d.Failure.Kind != contracts.DraftRepairCheckFailure {
		return contracts.DraftRepairFeedback{}, hostedHold("expected a current failure")
	}
	return d.Failure, nil
}

func ObserveDraftCI(ctx context.Context, t DelegatedTarget, e contracts.Enrollment, publication string) (DraftCI, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	if !ok || reader.service == nil || reader.root != root {
		return DraftCI{}, hostedHold("independent repair reader unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return observeDraftCI(ctx, &probe{origin: apiOrigin}, t, e, publication, time.Now)
}

func observeDraftCI(ctx context.Context, p *probe, t DelegatedTarget, e contracts.Enrollment, publication string, now func() time.Time) (DraftCI, error) {
	var empty DraftCI
	if e.Delivery == nil || e.Validate(now().UTC()) != nil || t.Pull.Validate() != nil || t.Pull.Scope != e.Scope || t.Pull.Base != e.BaseRevision ||
		t.Submitter.Validate() != nil || t.PublisherBotID == 0 || t.Branch != TrialBase || t.Strategy != "merge" || !contracts.IsDigest(publication) {
		return empty, hostedHold("unconfirmed repair target")
	}
	g := e.Delivery.RepairGrant
	if g.Validate() != nil || g.Repository != t.Repository || g.Issue != t.Issue || g.CriteriaSHA256 != t.Criteria {
		return empty, hostedHold("repair differs from enrolled task")
	}
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	path := fmt.Sprintf("%s/pulls/%d", root, t.Pull.PullNumber)
	target := Target{RepositoryID: t.Repository.ID, HeadRepositoryID: t.Repository.ID, DraftID: t.Pull.PullID, DraftNumber: t.Pull.PullNumber, BaseSHA: t.Pull.Base, HeadSHA: t.Pull.Head, BaseBranch: t.Branch, HeadBranch: trialBranch(t.Issue)}
	read := func() (time.Time, error) {
		if err := confirmReviewBase(ctx, p, t.Repository, t.Branch, t.Strategy, t.Pull); err != nil {
			return time.Time{}, err
		}
		if readDraftBranch(ctx, p, root, target.HeadBranch, target.HeadSHA).State != "matches_intent" {
			return time.Time{}, hostedHold("draft branch changed")
		}
		var pr struct {
			pull
			Comments *int       `json:"comments"`
			Inline   *int       `json:"review_comments"`
			Author   appAccount `json:"user"`
			Created  time.Time  `json:"created_at"`
		}
		if _, why := p.get(ctx, path, &pr); why != "" || pr.State != "open" || pr.Draft == nil || !*pr.Draft || pr.Merged == nil || *pr.Merged ||
			target.matchPull(pr.pull, true) != "" || pr.Author.Type != "Bot" || pr.Author.ID != t.PublisherBotID || pr.Comments == nil || *pr.Comments != 0 || pr.Inline == nil || *pr.Inline != 0 ||
			pr.Created.Before(e.IssuedAt.Truncate(time.Second)) || pr.Created.After(now()) {
			return time.Time{}, hostedHold("draft changed or needs human inspection")
		}
		return pr.Created.UTC(), nil
	}
	created, err := read()
	if err != nil {
		return empty, err
	}
	var first DraftCI
	for pass := range 2 {
		var suites struct {
			Count *int `json:"total_count"`
		}
		if _, why := p.get(ctx, root+"/commits/"+t.Pull.Head+"/check-suites?per_page=1", &suites); why != "" || suites.Count == nil || *suites.Count < 1 || *suites.Count >= maxSuites {
			return empty, hostedHold("unconfirmed check inventory")
		}
		_, runs, err := delegatedInventory(ctx, p, t, root, repairFiles(e.Delivery.File))
		if err != nil {
			return empty, err
		}
		check, inventory, err := draftInventory(t, target, g.Check, runs, created, now())
		if err != nil {
			return empty, err
		}
		latest, err := read()
		if err != nil || !latest.Equal(created) || ctx.Err() != nil || e.Validate(now().UTC()) != nil {
			return empty, hostedHold("draft or enrollment changed")
		}
		result := DraftCI{Pull: t.Pull, PublicationSHA256: publication, ChecksSHA256: inventory}
		if check.ID != 0 {
			digest, err := contracts.Digest(check)
			if err != nil {
				return empty, err
			}
			result.Failure = contracts.DraftRepairFeedback{Kind: contracts.DraftRepairCheckFailure, RepositoryID: fmt.Sprint(t.Repository.ID), PullRequestID: fmt.Sprint(t.Pull.PullID), PullRequestNumber: fmt.Sprint(t.Pull.PullNumber), BaseRevision: t.Pull.Base, HeadRevision: t.Pull.Head, PublicationSHA256: publication, EvidenceID: fmt.Sprint(check.ID), EvidenceSHA256: digest}
		}
		if pass != 0 && result != first {
			return empty, hostedHold("CI changed during observation")
		}
		first = result
	}
	return first, nil
}

// Use the full run list, including reruns. All other checks must be green.
// Retain the original failure proof and separately bind the complete inventory.
func draftInventory(t DelegatedTarget, target Target, pin contracts.ReviewCheck, runs []checkRun, created, now time.Time) (Check, string, error) {
	checks := delegatedChecks(t.Profiles)
	remaining := map[string]contracts.ReviewCheck{}
	for _, c := range checks[:4] {
		remaining[c.Name] = c
	}
	if want, ok := remaining[pin.Name]; !ok || want != pin {
		return Check{}, "", hostedHold("repair producer is not required CI")
	}
	// JSON sorts the run IDs, so pagination order cannot affect the digest.
	inventory := make(map[uint64]Check, len(runs))
	var failed Check

	for _, run := range runs {
		if run.ID == 0 || inventory[run.ID].ID != 0 || run.HeadSHA != t.Pull.Head || run.Status != "completed" || run.CompletedAt == nil || run.CompletedAt.IsZero() || run.CompletedAt.After(now) {
			return Check{}, "", hostedHold("incomplete or ambiguous repair evidence")
		}

		for _, c := range checks {
			if run.Name == c.Name {
				if remaining[c.Name] != c || run.App.ID != c.AppID || run.CompletedAt.Before(created) || len(run.PullRequests) != 1 || target.matchPull(run.PullRequests[0], false) != "" {
					return Check{}, "", hostedHold("unexpected check producer or rerun")
				}
				delete(remaining, c.Name)
			}
		}
		completed := run.CompletedAt.UTC()
		check := Check{ID: run.ID, AppID: run.App.ID, HeadSHA: run.HeadSHA, Name: run.Name, Status: run.Status, Conclusion: run.Conclusion, CompletedAt: &completed}
		inventory[run.ID] = check
		if run.Name == pin.Name && run.Conclusion == "failure" {
			failed = check
		} else if run.Conclusion != "success" {
			return Check{}, "", hostedHold("another check needs inspection")
		}
	}
	if len(remaining) != 0 {
		return Check{}, "", hostedHold("missing required CI")
	}

	digest, err := contracts.Digest(inventory)
	return failed, digest, err
}

// repairFiles restricts draft preflight and independent failure reads to a single enrolled
// modification. This predicate is never used for final acceptance or merge.
func repairFiles(enrolled string) func(string, int, []delegatedFile) bool {
	return func(dir string, count int, files []delegatedFile) bool {
		if count != 1 || len(files) != 1 || files[0].Name != enrolled {
			return false
		}
		if delegatedFiles(dir, count, files) {
			return true
		}
		f := files[0]
		return dir == "docs/trials" && strings.HasPrefix(enrolled, dir+"/") &&
			contracts.PythonCheckPath(enrolled) && f.Status == "modified" && f.Previous == "" &&
			f.Patch != "" && f.Changes > 0 && f.Changes <= 100
	}
}

// RequiredTrialCI excludes the review and policy checks from repair grants.
func RequiredTrialCI(check contracts.ReviewCheck) bool {
	checks := delegatedChecks(contracts.ReviewProfiles{})
	for _, c := range checks[:4] {
		if c == check {
			return true
		}
	}
	return false
}
