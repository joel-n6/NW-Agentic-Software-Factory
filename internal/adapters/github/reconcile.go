package github

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// DraftIntent is the operator-approved binding recorded before dispatch. The
// target has no draft IDs because GitHub can only assign them afterward.
type DraftIntent struct {
	SchemaVersion   int    `json:"schema_version"`
	Target          Target `json:"target"`
	AppBotID        uint64 `json:"app_bot_id,string"`
	Marker          string `json:"marker"`
	RepairParentSHA string `json:"repair_parent_sha,omitempty"`
}

// DraftIDs identifies a pull request observed independently of its intent.
type DraftIDs struct {
	Number uint64 `json:"number,string"`
	ID     uint64 `json:"id,string"`
}

type DraftReconciliation struct {
	SchemaVersion       int                     `json:"schema_version"`
	IntentBindingSHA256 string                  `json:"intent_binding_sha256"`
	Target              Target                  `json:"target"`
	ObservedDraft       *DraftIDs               `json:"observed_draft,omitempty"`
	BranchObservation   *DraftBranchObservation `json:"branch_observation,omitempty"`
	State               string                  `json:"state"`
	Reason              string                  `json:"reason"`
	ObservedAt          time.Time               `json:"observed_at"`
	APIRequests         int                     `json:"api_requests"`
}

// DraftBranchObservation reports separate, point-in-time ref observations
// when the draft remains unresolved.
type DraftBranchObservation struct {
	Base DraftBranchRef `json:"base"`
	Head DraftBranchRef `json:"head"`
}

type DraftBranchRef struct {
	State  string `json:"state"`
	SHA    string `json:"sha,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type reconciledPull struct {
	pull
	Body string `json:"body"`
	User struct {
		ID   uint64 `json:"id"`
		Type string `json:"type"`
	} `json:"user"`
}

// ReconcileDraft only observes public GitHub resources. Retained response IDs
// select an exact lookup independently of the immutable draft intent.
func ReconcileDraft(ctx context.Context, e contracts.Enrollment, intent DraftIntent, retained DraftIDs) (DraftReconciliation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return reconcileDraft(ctx, e, intent, retained, client, apiOrigin, time.Now)
}

func reconcileDraft(ctx context.Context, e contracts.Enrollment, intent DraftIntent, retained DraftIDs, client *http.Client, origin string, now func() time.Time) (out DraftReconciliation, err error) {
	target := intent.Target
	if err := target.validateTarget(e); err != nil {
		return out, err
	}
	if intent.SchemaVersion != contracts.Version || intent.AppBotID == 0 || !contracts.IsDigest(intent.Marker) ||
		target.DraftID != 0 || target.DraftNumber != 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "intent requires a reviewed App bot and marker with no issued draft IDs")
	}
	if (retained.ID == 0) != (retained.Number == 0) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply both retained draft IDs or neither")
	}
	digest, err := contracts.Digest(intent)
	if err != nil {
		return out, err
	}
	out = DraftReconciliation{SchemaVersion: contracts.Version, IntentBindingSHA256: digest, Target: target}
	requests := probe{client: client, origin: origin}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), requests.count
	}()
	result := func(state, reason string) {
		out.State, out.Reason = state, reason
	}
	if target.HeadRepositoryID != target.RepositoryID {
		result("unsupported", "fork_head")
		return out, nil
	}
	if len(target.HeadSHA) != len(e.BaseRevision) {
		return out, contracts.Reject(contracts.CodeInvalid, "same-repository head requires a full revision in the enrolled base's object format")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	root := "/repos/" + target.Owner + "/" + target.Repository
	if state, reason := checkDraftRepository(ctx, &requests, root, target); reason != "" {
		result(state, reason)
		return out, nil
	}
	confirmBranches := func(observation DraftBranchObservation) {
		// Ref responses do not include a repository ID. Recheck the name's
		// identity before reporting any ref or draft observations.
		if state, reason := checkDraftRepository(ctx, &requests, root, target); reason != "" {
			result(state, reason)
			return
		}
		out.BranchObservation = &observation
	}
	readUnresolvedBranches := func() {
		confirmBranches(DraftBranchObservation{
			Base: readDraftBranch(ctx, &requests, root, target.BaseBranch, target.BaseSHA),
			Head: readDraftBranch(ctx, &requests, root, target.HeadBranch, target.HeadSHA),
		})
	}

	lookup := retained
	if lookup.Number == 0 {
		var state, reason string
		lookup, state, reason = findDraft(ctx, &requests, root, target)
		if reason != "" {
			result(state, reason)
			if reason == "no_draft_observed" || reason == "multiple_pull_requests_for_head" {
				readUnresolvedBranches()
			}
			return out, nil
		}
	}
	target.DraftNumber, target.DraftID = lookup.Number, lookup.ID

	path := root + "/pulls/" + strconv.FormatUint(target.DraftNumber, 10)
	readDraft := func() (pull, bool) {
		var p reconciledPull
		if _, reason := requests.get(ctx, path, &p); reason != "" {
			result("unconfirmed", "draft_"+reason)
			return pull{}, false
		}
		if reason := target.matchPull(p.pull, false); reason != "" {
			result("blocked", reason)
			return pull{}, false
		}
		if p.User.ID != intent.AppBotID || p.User.Type != "Bot" || !hasDraftMarker(p.Body, intent.Marker) {
			result("blocked", "draft_correlation_unconfirmed")
			return pull{}, false
		}
		if p.Merged == nil || (p.State != "open" && p.State != "closed") ||
			(p.State == "open" && (p.Draft == nil || *p.Merged)) {
			result("unconfirmed", "draft_state_unconfirmed")
			return pull{}, false
		}
		return p.pull, true
	}
	if _, ok := readDraft(); !ok {
		if out.Reason == "draft_resource_unavailable" {
			readUnresolvedBranches()
		}
		return out, nil
	}
	var branches DraftBranchObservation
	for _, branch := range []struct {
		name, sha, changed string
		observation        *DraftBranchRef
	}{
		{target.BaseBranch, target.BaseSHA, "draft_base_changed", &branches.Base},
		{target.HeadBranch, target.HeadSHA, "draft_head_changed", &branches.Head},
	} {
		ref := readDraftBranch(ctx, &requests, root, branch.name, branch.sha)
		if ref.Reason != "" {
			result("unconfirmed", "branch_"+ref.Reason)
			return out, nil
		}
		if ref.State == "differs_from_intent" {
			result("blocked", branch.changed)
			return out, nil
		}
		*branch.observation = ref
	}
	p, ok := readDraft()
	if !ok {
		if out.Reason == "draft_resource_unavailable" {
			confirmBranches(branches)
		}
		return out, nil
	}
	out.ObservedDraft = &DraftIDs{Number: p.Number, ID: p.ID}
	if reason := target.matchPull(p, true); reason != "" {
		result("blocked", reason)
		return out, nil
	}
	result("draft_observed", "exact_open_draft_observed")
	return out, nil
}

func checkDraftRepository(ctx context.Context, requests *probe, root string, target Target) (state, reason string) {
	var repo repository
	if _, reason := requests.get(ctx, root, &repo); reason != "" {
		return "unconfirmed", "repository_" + reason
	}
	if repo.ID == 0 || repo.FullName == "" {
		return "unconfirmed", "repository_identity_unconfirmed"
	}
	if repo.ID != target.RepositoryID || !strings.EqualFold(repo.FullName, target.Owner+"/"+target.Repository) {
		return "blocked", "repository_identity_changed"
	}
	return "", ""
}

func readDraftBranch(ctx context.Context, requests *probe, root, branch, expectedSHA string) DraftBranchRef {
	var ref reference
	if _, reason := requests.get(ctx, root+"/git/ref/heads/"+branch, &ref); reason != "" {
		if reason == "resource_unavailable" {
			return DraftBranchRef{State: "not_observed", Reason: reason}
		}
		return DraftBranchRef{State: "unconfirmed", Reason: reason}
	}
	if !ref.valid() || ref.Name != "refs/heads/"+branch || len(ref.Object.SHA) != len(expectedSHA) {
		return DraftBranchRef{State: "unconfirmed", Reason: "identity_unconfirmed"}
	}
	if ref.Object.SHA != expectedSHA {
		return DraftBranchRef{State: "differs_from_intent", SHA: ref.Object.SHA}
	}
	return DraftBranchRef{State: "matches_intent", SHA: ref.Object.SHA}
}

type pullIdentity struct {
	ID     uint64 `json:"id"`
	Number uint64 `json:"number"`
}

func pullsForHead(owner, branch string) string {
	query := url.Values{"state": {"all"}, "head": {owner + ":" + branch}, "per_page": {strconv.Itoa(pageSize)}}
	return "/pulls?" + query.Encode()
}

func findDraft(ctx context.Context, requests *probe, root string, target Target) (DraftIDs, string, string) {
	var list *[]pullIdentity
	header, reason := requests.get(ctx, root+pullsForHead(target.Owner, target.HeadBranch), &list)
	if reason != "" {
		return DraftIDs{}, "unconfirmed", "draft_list_" + reason
	}
	// Only a complete bounded listing establishes a unique candidate. Filter
	// by head only so retargeted or closed pull requests keep the intent held.
	if list == nil || len(*list) >= pageSize || len(header.Values("Link")) != 0 {
		return DraftIDs{}, "unconfirmed", "draft_inventory_incomplete"
	}
	switch len(*list) {
	case 0:
		return DraftIDs{}, "unconfirmed", "no_draft_observed"
	case 1:
		if p := (*list)[0]; p.ID != 0 && p.Number != 0 {
			return DraftIDs{Number: p.Number, ID: p.ID}, "", ""
		}
		return DraftIDs{}, "unconfirmed", "draft_inventory_incomplete"
	default:
		return DraftIDs{}, "ambiguous", "multiple_pull_requests_for_head"
	}
}

func hasDraftMarker(body, marker string) bool {
	line := "<!-- factory-draft-intent: " + marker + " -->"
	if strings.Count(body, line) != 1 {
		return false
	}
	for part := range strings.SplitSeq(body, "\n") {
		if strings.TrimSuffix(part, "\r") == line {
			return true
		}
	}
	return false
}
