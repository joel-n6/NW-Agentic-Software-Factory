package github

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialBase is intentionally separate from the integration and release branches.
const TrialBase = "joel/unattended-69-base"
const TrialFile = "docs/trials/unattended.md"

type TrialPublisher struct {
	Evidence     string
	decision     string
	Target       DelegatedTarget
	Installation AppInstallationTarget
	JWT          func(uint64) (io.Reader, error)
	Guard        func(context.Context) error
}

func (t TrialPublisher) root() string {
	return "/repos/" + t.Target.Repository.Owner + "/" + t.Target.Repository.Name
}
func (t TrialPublisher) branch() string {
	return fmt.Sprintf("joel/unattended-69-candidate-%d", t.Target.Issue)
}

func (t TrialPublisher) preflight(ctx context.Context, p *probe) (TrialTask, error) {
	a := t.Target
	r, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || r.root != t.root() || a.Branch != TrialBase || a.Directory != "docs/trials" || a.Repository.Validate() != nil || a.Submitter.Validate() != nil || a.PublisherBotID == 0 || a.Issue == 0 || a.Strategy != "merge" || !revision.MatchString(a.Pull.Base) || t.Installation.AppID == a.Profiles.Code.AppID || t.Guard == nil || t.JWT == nil {
		return TrialTask{}, hostedHold("isolated target required")
	}
	if err := t.Guard(ctx); err != nil {
		return TrialTask{}, err
	}
	rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, t.root(), a.Branch)
	if err != nil || !delegatedRules(rules, a.Profiles) {
		return TrialTask{}, hostedHold("trial protections changed")
	}
	var branch struct {
		Protected *bool `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, why := p.get(ctx, t.root()+"/branches/"+url.PathEscape(a.Branch), &branch); why != "" || branch.Protected == nil || !*branch.Protected || branch.Commit.SHA != a.Pull.Base {
		return TrialTask{}, hostedHold("trial base changed")
	}
	task, err := readTrialTask(ctx, p, a)
	if err != nil || task.File != TrialFile {
		return TrialTask{}, hostedHold("trial issue changed")
	}
	return task, nil
}

func (t TrialPublisher) write(ctx context.Context, p *probe, permission, method, path string, body any, status int, out any) error {
	if _, err := t.preflight(ctx, p); err != nil {
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	a := t.Target
	target := Target{Owner: a.Repository.Owner, Repository: a.Repository.Name, RepositoryID: a.Repository.ID, HeadRepositoryID: a.Repository.ID, BaseBranch: a.Branch, BaseSHA: a.Pull.Base, HeadBranch: t.branch(), HeadSHA: a.Pull.Head, Scope: a.Pull.Scope, Deadline: time.Now().Add(90 * time.Second)}
	token, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return err
	}
	observed, err := withVerifiedRepositoryApp(ctx, target, t.Installation, "push", permission, token, p.client, p.origin, apiVersion, time.Now, a.PublisherBotID,
		func(op context.Context, api *appScopeHTTP, bearer string, expires time.Time) error {
			if _, err := t.preflight(op, p); err != nil {
				return err
			}
			if strings.HasSuffix(path, "/comments") {
				if err := confirmOpenReviewPull(op, p, a.Repository, a.Branch, a.Strategy, a.Pull); err != nil {
					return err
				}
				var pr humanMergePull
				if _, why := p.get(op, fmt.Sprintf("%s/pulls/%d", t.root(), a.Pull.PullNumber), &pr); why != "" || !matchesOpenReviewPull(pr.pull, a.Repository, a.Branch, a.Pull) || pr.Head.Ref != t.branch() || pr.Author.ID != a.PublisherBotID || pr.Author.Type != "Bot" {
					return hostedHold("review request target changed")
				}
			}
			if strings.HasSuffix(path, "/merge") {
				proof, err := ObserveDelegatedReview(op, a)
				if err != nil || proof != t.Evidence {
					return hostedHold("review evidence changed before merge")
				}
				if err := ConfirmDelegatedMerge(op, a, t.decision); err != nil {
					return err
				}
			}
			return t.guardedWrite(op, expires, func() error {
				if _, _, why := api.request(op, method, t.root()+path, bearer, string(raw), status, out); why != "" {
					return hostedHold("publication uncertain, reconcile before another attempt")
				}
				return nil
			})
		})
	if err != nil {
		return err
	}
	if observed.State != "verified" || observed.RevocationStatus != "revoked" {
		return hostedHold("publisher scope or revocation unconfirmed")
	}
	return nil
}

// Preflight reads can outlive a settings revision. Check again immediately
// before every write, including ref, content and pull request creation.
func (t TrialPublisher) guardedWrite(ctx context.Context, expires time.Time, write func() error) error {
	if t.Guard == nil {
		return hostedHold("missing trial guard")
	}
	if err := t.Guard(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(expires) {
		return hostedHold("publisher expired")
	}
	return write()
}

// OpenTrial creates a fresh ref, one documentation commit and a ready PR.
// A pre-existing ref or any uncertain response stops the run without a retry.
func (t TrialPublisher) OpenTrial(ctx context.Context) (contracts.ReviewPullIdentity, error) {
	var empty contracts.ReviewPullIdentity
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	task, err := t.preflight(ctx, p)
	if err != nil {
		return empty, err
	}
	a := t.Target
	before, blob, err := trialBlob(ctx, p, t.root(), task.File, a.Pull.Base)
	if err != nil || !strings.HasSuffix(before, "\n") || strings.Contains(before, task.Paragraph) {
		return empty, hostedHold("unexpected trial input")
	}
	ref := "refs/heads/" + t.branch()
	var created struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err = t.write(ctx, p, "contents", http.MethodPost, "/git/refs", map[string]string{"ref": ref, "sha": a.Pull.Base}, 201, &created)
	if err != nil || created.Ref != ref || created.Object.SHA != a.Pull.Base {
		return empty, hostedHold("trial ref uncertain")
	}
	var written struct {
		Commit struct {
			SHA     string `json:"sha"`
			Parents []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
		} `json:"commit"`
	}
	edit := map[string]string{"branch": t.branch(), "sha": blob, "message": fmt.Sprintf("Apply documentation request #%d", a.Issue), "content": base64.StdEncoding.EncodeToString([]byte(before + "\n" + task.Paragraph + "\n"))}
	err = t.write(ctx, p, "contents", http.MethodPut, "/contents/"+task.File, edit, 200, &written)
	c := written.Commit
	if err != nil || len(c.Parents) != 1 || c.Parents[0].SHA != a.Pull.Base || c.SHA == a.Pull.Base || !revision.MatchString(c.SHA) {
		return empty, hostedHold("trial commit uncertain")
	}
	request := map[string]string{"base": a.Branch, "head": t.branch(), "title": fmt.Sprintf("Verify unattended documentation change for #%d", a.Issue), "body": fmt.Sprintf("Isolated qualification for #%d. Please verify the requested paragraph and the protected checks.", a.Issue)}
	var pr humanMergePull
	if err = t.write(ctx, p, "pull_requests", http.MethodPost, "/pulls", request, 201, &pr); err != nil {
		return empty, err
	}
	id := contracts.ReviewPullIdentity{Scope: a.Pull.Scope, PullNumber: pr.Number, PullID: pr.ID, Base: a.Pull.Base, Head: c.SHA}
	if id.Validate() != nil || !matchesOpenReviewPull(pr.pull, a.Repository, a.Branch, id) || pr.Head.Ref != t.branch() || pr.Author.ID != a.PublisherBotID || pr.Author.Type != "Bot" {
		return empty, hostedHold("unexpected published trial")
	}
	return id, nil
}

func (t TrialPublisher) MergeTrial(ctx context.Context, digest string) (string, error) {
	a := t.Target
	if !contracts.IsDigest(t.Evidence) || !contracts.IsDigest(digest) || a.Pull.Validate() != nil {
		return "", hostedHold("missing decision")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	if _, err := t.preflight(ctx, p); err != nil {
		return "", err
	}
	t.decision = digest
	var reply struct {
		Merged *bool  `json:"merged"`
		SHA    string `json:"sha"`
	}
	path := fmt.Sprintf("/pulls/%d", a.Pull.PullNumber)
	err := t.write(ctx, p, "contents", http.MethodPut, path+"/merge", map[string]string{"sha": a.Pull.Head, "merge_method": "merge"}, 200, &reply)
	if err != nil || reply.Merged == nil || !*reply.Merged || !revision.MatchString(reply.SHA) {
		return "", hostedHold("merge unconfirmed")
	}
	return t.confirmTrialMerge(ctx, p, reply.SHA)
}

// confirmTrialMerge only reads. An uncertain result must never replay the PUT.
func (t TrialPublisher) confirmTrialMerge(ctx context.Context, p *probe, merged string) (string, error) {
	a := t.Target
	if !revision.MatchString(merged) || merged == a.Pull.Base || merged == a.Pull.Head {
		return "", hostedHold("invalid trial merge revision")
	}
	var pr humanMergePull
	path := fmt.Sprintf("%s/pulls/%d", t.root(), a.Pull.PullNumber)
	if _, why := p.get(ctx, path, &pr); why != "" {
		return "", hostedHold("merged PR unavailable: " + why)
	}
	if pr.ID != a.Pull.PullID || pr.Number != a.Pull.PullNumber ||
		pr.Base.Repo.ID != a.Repository.ID || pr.Base.Ref != a.Branch || pr.Base.SHA != a.Pull.Base ||
		pr.Head.Repo.ID != a.Repository.ID || pr.Head.Ref != t.branch() || pr.Head.SHA != a.Pull.Head ||
		pr.Author.ID != a.PublisherBotID || pr.Author.Type != "Bot" || pr.Draft == nil || *pr.Draft {
		return "", hostedHold("merged PR identity differs")
	}
	if pr.State != "closed" || pr.Merged == nil || !*pr.Merged || pr.MergedAt == nil || pr.MergedAt.IsZero() ||
		pr.MergedBy.ID != a.PublisherBotID || pr.MergedBy.Type != "Bot" ||
		(pr.MergeCommit != "" && pr.MergeCommit != merged) {
		return "", hostedHold("merged PR outcome differs")
	}

	// The pinned API can omit merge_commit_sha. Bind the merge response to
	// this PR through its complete timeline, even when the field is present.
	var events []struct {
		Event   string     `json:"event"`
		Commit  string     `json:"commit_id"`
		Actor   appAccount `json:"actor"`
		Created time.Time  `json:"created_at"`
	}
	timeline := fmt.Sprintf("%s/issues/%d/timeline?per_page=100", t.root(), a.Pull.PullNumber)
	if h, why := p.get(ctx, timeline, &events); why != "" || len(h.Values("Link")) != 0 || len(events) >= 100 {
		return "", hostedHold("merge timeline incomplete")
	}
	found := false
	for _, event := range events {
		if event.Event != "merged" {
			continue
		}
		if found || event.Commit != merged || event.Actor.ID != a.PublisherBotID || event.Actor.Type != "Bot" || !event.Created.Equal(*pr.MergedAt) {
			return "", hostedHold("merge event differs")
		}
		found = true
	}
	if !found {
		return "", hostedHold("merge event missing")
	}

	// The repository commits endpoint nests the tree under commit, unlike
	// the Git database endpoint. Both reads use the existing reader scope.
	type trialCommit struct {
		SHA     string            `json:"sha"`
		Parents []stagedGitObject `json:"parents"`
		Commit  struct {
			Tree stagedGitObject `json:"tree"`
		} `json:"commit"`
	}
	var commit, candidate trialCommit
	if _, why := p.get(ctx, t.root()+"/commits/"+merged, &commit); why != "" || commit.SHA != merged ||
		len(commit.Parents) != 2 || commit.Parents[0].SHA != a.Pull.Base || commit.Parents[1].SHA != a.Pull.Head {
		return "", hostedHold("trial merge ancestry unconfirmed")
	}
	if !commit.Commit.Tree.validFor(merged) {
		return "", hostedHold("trial merge tree unconfirmed")
	}
	if _, why := p.get(ctx, t.root()+"/commits/"+a.Pull.Head, &candidate); why != "" ||
		candidate.SHA != a.Pull.Head || !candidate.Commit.Tree.validFor(a.Pull.Head) || candidate.Commit.Tree != commit.Commit.Tree {
		return "", hostedHold("trial merge tree unconfirmed")
	}
	var tip struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, why := p.get(ctx, t.root()+"/branches/"+url.PathEscape(a.Branch), &tip); why != "" {
		return "", hostedHold("merged branch unavailable: " + why)
	}
	if tip.Commit.SHA != merged {
		return "", hostedHold("merged tip differs")
	}
	return merged, nil
}

// CheckAdmission verifies the source and both publisher capabilities before
// consuming the one-shot journal. No repository mutation callback is supplied.
func (t TrialPublisher) CheckAdmission(ctx context.Context) error {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	task, err := t.preflight(ctx, p)
	if err != nil {
		return err
	}
	a := t.Target
	tree, err := trialTree(ctx, p, t.root(), a.Pull.Base)
	if err != nil {
		return err
	}
	before, blob, err := trialBlob(ctx, p, t.root(), task.File, a.Pull.Base)
	if err != nil || tree[task.File].SHA != blob || !strings.HasSuffix(before, "\n") || strings.Contains(before, task.Paragraph) {
		return hostedHold("unexpected trial source")
	}
	for _, permission := range []string{"contents", "pull_requests"} {
		if err = t.Guard(ctx); err != nil {
			return err
		}
		token, e := t.JWT(t.Installation.AppID)
		if e != nil {
			return e
		}
		target := Target{Owner: a.Repository.Owner, Repository: a.Repository.Name, RepositoryID: a.Repository.ID, Deadline: time.Now().Add(45 * time.Second)}
		check, e := withVerifiedRepositoryApp(ctx, target, t.Installation, "push", permission, token, p.client, p.origin, apiVersion, time.Now, a.PublisherBotID, nil)
		if e != nil || check.State != "verified" || check.RevocationStatus != "revoked" {
			return hostedHold("publisher scope unconfirmed")
		}
	}
	return t.Guard(ctx)
}
