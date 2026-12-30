package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const repairTitle = "Factory fixture candidate"

// RepairDraftBody produces the exact bytes for both reservation and readback.
// Only the opaque handoff marker crosses the public boundary.
func RepairDraftBody(scope TrialWriteScope, marker string) ([]byte, error) {
	if scope.Repository.Validate() != nil || scope.Issue == 0 || scope.Publisher == 0 ||
		scope.Branch != trialBranch(scope.Issue) || !revision.MatchString(scope.Base) ||
		!contracts.IsDigest(scope.Criteria) || !contracts.IsDigest(marker) {
		return nil, hostedHold("unconfirmed repair branch")
	}
	return json.Marshal(map[string]any{"title": repairTitle, "body": repairMarker(marker),
		"base": TrialBase, "head": scope.Branch, "draft": true}, json.Deterministic(true))
}

func repairMarker(marker string) string { return "<!-- factory-draft-intent: " + marker + " -->" }

// RecoverRepairDraft can identify a lost creation response. It cannot issue a
// replacement write, authorize a correction or substitute for CI observation.
func RecoverRepairDraft(ctx context.Context, intent TrialWriteIntent, marker string, bot uint64, profiles contracts.ReviewProfiles, e contracts.Enrollment, admitted time.Time) (contracts.ReviewPullIdentity, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != "/repos/"+intent.Repository.Owner+"/"+intent.Repository.Name {
		return contracts.ReviewPullIdentity{}, hostedHold("independent repair reader unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return recoverRepairDraft(ctx, &probe{origin: apiOrigin}, intent, marker, bot, profiles, e, admitted, time.Now)
}

func recoverRepairDraft(ctx context.Context, p *probe, intent TrialWriteIntent, marker string, bot uint64, profiles contracts.ReviewProfiles, e contracts.Enrollment, admitted time.Time, now func() time.Time) (contracts.ReviewPullIdentity, error) {
	var empty contracts.ReviewPullIdentity
	raw, err := RepairDraftBody(intent.TrialWriteScope, marker)
	if err != nil || intent.RequestSHA256 != contracts.SHA256(raw) || intent.Operation != "draft" || intent.PullNumber != 0 ||
		bot == 0 || e.Delivery == nil || e.Validate(now().UTC()) != nil || admitted.Before(e.IssuedAt) || admitted.After(now()) ||
		intent.Base != e.BaseRevision || !revision.MatchString(intent.Head) || intent.Head == intent.Base {
		return empty, hostedHold("draft intent differs from admission")
	}
	g := e.Delivery.RepairGrant
	if g.Validate() != nil || g.Repository != intent.Repository || g.Issue != intent.Issue || g.CriteriaSHA256 != intent.Criteria {
		return empty, hostedHold("unconfirmed repair enrollment")
	}
	root := "/repos/" + g.Repository.Owner + "/" + g.Repository.Name
	target := Target{Owner: g.Repository.Owner, RepositoryID: g.Repository.ID, HeadRepositoryID: g.Repository.ID, BaseBranch: TrialBase, HeadBranch: intent.Branch, BaseSHA: intent.Base, HeadSHA: intent.Head}
	var proof contracts.ReviewPullIdentity
	for pass := range 2 {
		ids, _, why := findDraft(ctx, p, root, target)
		if why != "" {
			return empty, hostedHold("repair draft inventory unconfirmed")
		}
		target.DraftID, target.DraftNumber = ids.ID, ids.Number
		id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: ids.ID, PullNumber: ids.Number, Base: intent.Base, Head: intent.Head}
		if id.Validate() != nil || pass > 0 && id != proof {
			return empty, hostedHold("draft identity changed")
		}
		if err := confirmReviewBase(ctx, p, g.Repository, TrialBase, "merge", id); err != nil {
			return empty, err
		}
		rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, TrialBase)
		if err != nil || !delegatedRules(rules, profiles) {
			return empty, hostedHold("repair branch protections changed")
		}
		if readDraftBranch(ctx, p, root, intent.Branch, intent.Head).State != "matches_intent" {
			return empty, hostedHold("draft branch changed")
		}
		var pr struct {
			pull
			Author  appAccount `json:"user"`
			Title   string     `json:"title"`
			Body    string     `json:"body"`
			Created time.Time  `json:"created_at"`
		}
		if _, why := p.get(ctx, fmt.Sprintf("%s/pulls/%d", root, ids.Number), &pr); why != "" || pr.State != "open" || pr.Merged == nil || pr.Draft == nil || target.matchPull(pr.pull, true) != "" ||
			pr.Author.Type != "Bot" || pr.Author.ID != bot || pr.Title != repairTitle || pr.Body != repairMarker(marker) ||
			pr.Created.Before(admitted.Truncate(time.Second)) || pr.Created.After(now()) || e.Validate(now().UTC()) != nil || ctx.Err() != nil {
			return empty, hostedHold("unconfirmed original repair draft")
		}
		proof = id
	}
	return proof, nil
}
