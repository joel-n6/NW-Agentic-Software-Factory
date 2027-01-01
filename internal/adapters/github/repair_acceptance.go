package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"regexp"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Only evaluate a bounded expression with known semantics. The observer
// holds its own signing key and must never import or run a candidate.
var clampModule = regexp.MustCompile(`^def clamp_percent\(value\):\n    return (min\(100, *max\(0, *value\)\)|max\(0, *min\(100, *value\)\))\n$`)

// Admission and the independent observer require the same trusted task.
// The criteria digest alone cannot establish that the issue is actionable.
func confirmRepairIssue(ctx context.Context, p *probe, t DelegatedTarget, task contracts.PublicFileTask) error {
	body, err := readTrustedIssue(ctx, p, t)
	var input contracts.PublicFileTask
	if err != nil || json.Unmarshal([]byte(body), &input, json.RejectUnknownMembers(true)) != nil || input != task {
		return hostedHold("issue differs from the signed repair task")
	}
	return nil
}

func AcceptRepairTrial(ctx context.Context, t DelegatedTarget, taskPin string) (string, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != "/repos/"+t.Repository.Owner+"/"+t.Repository.Name {
		return "", hostedHold("independent acceptance reader unavailable")
	}
	return acceptRepairTrial(ctx, &probe{origin: apiOrigin}, t, taskPin)
}

func acceptRepairTrial(ctx context.Context, p *probe, t DelegatedTarget, taskPin string) (string, error) {
	task, _, err := contracts.RepairTrialInputs()
	digest, hashErr := contracts.Digest(task)
	if err != nil || hashErr != nil || digest != taskPin || t.Branch != TrialBase || t.Strategy != "merge" || t.Directory != "docs/trials" || t.PublisherBotID == 0 || t.Submitter.Validate() != nil || t.Issue == 0 {
		return "", hostedHold("unsupported repair acceptance scope")
	}
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	confirm := func() (int, error) {
		if err := confirmOpenReviewPull(ctx, p, t.Repository, t.Branch, t.Strategy, t.Pull); err != nil {
			return 0, err
		}
		if err := confirmRepairIssue(ctx, p, t, task); err != nil {
			return 0, err
		}
		var detail struct {
			pull
			Author  appAccount `json:"user"`
			Commits int        `json:"commits"`
			Files   int        `json:"changed_files"`
		}
		if _, why := p.get(ctx, fmt.Sprintf("%s/pulls/%d", root, t.Pull.PullNumber), &detail); why != "" || !matchesOpenReviewPull(detail.pull, t.Repository, t.Branch, t.Pull) || detail.Head.Ref != trialBranch(t.Issue) || detail.Author.Type != "Bot" || detail.Author.ID != t.PublisherBotID || detail.Files != 1 || (detail.Commits != 1 && detail.Commits != 2) {
			return 0, hostedHold("unexpected repair PR")
		}
		return detail.Commits, nil
	}
	count, err := confirm()
	if err != nil {
		return "", err
	}
	base, err := trialTree(ctx, p, root, t.Pull.Base)
	if err != nil {
		return "", err
	}
	before, b, err := trialBlob(ctx, p, root, task.File, t.Pull.Base)
	if err != nil || b != base[task.File].SHA || before != contracts.RepairTrialBase {
		return "", hostedHold("unexpected repair preimage")
	}
	// Inspect both commits. A reverted change outside the enrolled file
	// must not disappear into a clean net diff.
	sha := t.Pull.Head
	var revisions []string
	var finalBlob string
	for i := 0; i < count; i++ {
		var commit struct {
			SHA     string            `json:"sha"`
			Parents []stagedGitObject `json:"parents"`
		}
		if h, why := p.get(ctx, root+"/commits/"+sha, &commit); why != "" || len(h.Values("Link")) != 0 || commit.SHA != sha || len(commit.Parents) != 1 || !revision.MatchString(commit.Parents[0].SHA) || len(commit.Parents[0].SHA) != len(t.Pull.Base) || (commit.Parents[0].SHA == t.Pull.Base) != (i == count-1) || sha == t.Pull.Base || commit.Parents[0].SHA == sha {
			return "", hostedHold("unconfirmed repair lineage")
		}
		tree, err := trialTree(ctx, p, root, sha)
		if err != nil || compareTrialTree(task.File, base, tree) != nil {
			return "", hostedHold("change outside the repair task")
		}
		if i == 0 {
			after, h, err := trialBlob(ctx, p, root, task.File, sha)
			if err != nil || h != tree[task.File].SHA || !clampModule.MatchString(after) {
				return "", hostedHold("percentage change requires independent inspection")
			}
			finalBlob = h
		} else if tree[task.File].SHA == finalBlob {
			return "", hostedHold("empty correction")
		}
		revisions = append(revisions, sha)
		sha = commit.Parents[0].SHA
	}
	if sha != t.Pull.Base {
		return "", hostedHold("unexpected repair base")
	}
	if again, err := confirm(); err != nil || again != count || ctx.Err() != nil {
		return "", hostedHold("repair changed during acceptance")
	}
	return contracts.Digest(struct {
		Verifier, Criteria, Task, Before, After string
		Pull                                    contracts.ReviewPullIdentity
		Revisions                               []string
	}{"bounded-percent-v1", t.Criteria, taskPin, b, finalBlob, t.Pull, revisions})
}
