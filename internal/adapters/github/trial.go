package github

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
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

// TrialWriteScope is fixed at admission, before the PR or its head exists.
type TrialWriteScope struct {
	Repository contracts.PublicGitHubRepository `json:"repository"`
	Issue      uint64                           `json:"issue,string"`
	Criteria   string                           `json:"criteria_sha256"`
	Publisher  uint64                           `json:"publisher_app_id,string"`
	Branch     string                           `json:"branch"`
	Base       string                           `json:"base"`
}

func (t TrialPublisher) WriteScope() TrialWriteScope {
	a := t.Target
	return TrialWriteScope{Repository: a.Repository, Issue: a.Issue, Criteria: a.Criteria,
		Publisher: t.Installation.AppID, Branch: t.branch(), Base: a.Pull.Base}
}

// TrialWriteIntent records the exact request that may have reached GitHub.
// It contains no request body, credentials or assertion of success.
type TrialWriteIntent struct {
	Operation string `json:"operation"`
	TrialWriteScope
	Head          string `json:"head,omitempty"`
	PullNumber    uint64 `json:"pull_number,string,omitempty"`
	RequestSHA256 string `json:"request_sha256"`
}

type TrialPublisher struct {
	JourneyContent string
	Reserve        func(TrialWriteIntent) error
	Evidence       string
	decision       string
	Target         DelegatedTarget
	Installation   AppInstallationTarget
	JWT            func(uint64) (io.Reader, error)
	Guard          func(context.Context) error
}

func (t TrialPublisher) root() string {
	return "/repos/" + t.Target.Repository.Owner + "/" + t.Target.Repository.Name
}
func (t TrialPublisher) branch() string {
	return trialBranch(t.Target.Issue)
}

func trialBranch(issue uint64) string {
	return fmt.Sprintf("joel/unattended-69-candidate-%d", issue)
}

func (t TrialPublisher) preflight(ctx context.Context, p *probe) (TrialTask, error) {
	a := t.Target
	r, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || r.root != t.root() || !((a.Journey == nil && a.Branch == TrialBase && a.Directory == "docs/trials") || (a.journeyReady() && r.service != nil)) || a.Repository.Validate() != nil || a.Submitter.Validate() != nil || a.PublisherBotID == 0 || a.Issue == 0 || a.Strategy != "merge" || !revision.MatchString(a.Pull.Base) || t.Installation.AppID == a.Profiles.Code.AppID || t.Guard == nil || t.JWT == nil {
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
	if err != nil || task.File != a.trialFile() {
		return TrialTask{}, hostedHold("trial issue changed")
	}
	return task, nil
}

var errPullReplyLost = errors.New("trial PR response unavailable")
var errMergeReplyLost = errors.New("trial merge response unavailable")

func (t TrialPublisher) write(ctx context.Context, p *probe, permission, method, path string, body map[string]string, status int, out any) error {
	if _, err := t.preflight(ctx, p); err != nil {
		return err
	}
	raw, err := json.Marshal(body, json.Deterministic(true))
	if err != nil {
		return err
	}
	a := t.Target
	target := Target{Owner: a.Repository.Owner, Repository: a.Repository.Name, RepositoryID: a.Repository.ID, HeadRepositoryID: a.Repository.ID, BaseBranch: a.Branch, BaseSHA: a.Pull.Base, HeadBranch: t.branch(), HeadSHA: a.Pull.Head, Scope: a.Pull.Scope, Deadline: time.Now().Add(90 * time.Second)}
	token, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return err
	}
	var skipped bool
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
				// The Connector may have responded during credential preflight.
				next, done, err := t.readReviewRequest(op, p)
				if err != nil {
					return err
				}
				if done || next != body["body"] {
					skipped = true
					return nil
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
			return t.writeOnce(op, expires, path, body["body"], raw, func() error {
				_, code, why := api.request(op, method, t.root()+path, bearer, string(raw), status, out)
				return t.trialResponse(method, path, code, why)
			})
		})
	if err := trialWriteOutcome(observed, err); err != nil {
		return err
	}
	if skipped {
		return errReviewMoved
	}
	return nil
}

func (t TrialPublisher) trialResponse(method, path string, code int, why string) error {
	if why == "" {
		return nil
	}
	if code == 0 && why == "request_unavailable" {
		switch {
		case method == http.MethodPost && path == "/pulls":
			return errPullReplyLost
		case method == http.MethodPut && path == fmt.Sprintf("/pulls/%d/merge", t.Target.Pull.PullNumber):
			return errMergeReplyLost
		}
	}
	return hostedHold("publication uncertain, reconcile before another attempt")
}

func trialWriteOutcome(observed AppScopeObservation, err error) error {
	if err != nil && err != errMergeReplyLost && err != errPullReplyLost {
		return err
	}
	if observed.State != "verified" || observed.RevocationStatus != "revoked" {
		return hostedHold("publisher scope or revocation unconfirmed")
	}
	return err
}

// Derive a fixed journal key from the endpoint. An interrupted or denied
// write consumes the slot. Never retry from an intent alone.
func (t TrialPublisher) writeOnce(ctx context.Context, expires time.Time, path, comment string, raw []byte, send func() error) error {
	a := t.Target
	var operation string
	switch path {
	case "/git/refs":
		operation = "branch"
	case "/contents/" + a.trialFile():
		operation = "commit"
	case "/pulls":
		if !revision.MatchString(a.Pull.Head) || a.Pull.Head == a.Pull.Base {
			return hostedHold("missing trial candidate")
		}
		operation = "pull"
	case fmt.Sprintf("/issues/%d/comments", a.Pull.PullNumber):
		switch comment {
		case codeRequest:
			operation = "request-code"
		case securityRequest:
			operation = "request-security"
		default:
			return hostedHold("unknown trial review request")
		}
	case fmt.Sprintf("/pulls/%d/merge", a.Pull.PullNumber):
		operation = "merge"
	default:
		return hostedHold("unknown trial write")
	}
	if t.Reserve == nil {
		return hostedHold("trial journal unavailable")
	}
	intent := TrialWriteIntent{Operation: operation, TrialWriteScope: t.WriteScope(), Head: a.Pull.Head,
		PullNumber: a.Pull.PullNumber, RequestSHA256: contracts.SHA256(raw)}
	if err := t.Reserve(intent); err != nil {
		return err
	}
	// The journal sync can outlive the publisher or the admitted revision.
	return t.guardedWrite(ctx, expires, send)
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

// TrialOpenResult distinguishes a direct creation receipt from an independently recovered PR.
type TrialOpenResult struct {
	Pull       contracts.ReviewPullIdentity
	Reconciled bool
}

type trialOpenReply struct {
	humanMergePull
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Require the same plain document that independent acceptance expects.
// OpenTrial must enforce this even when called without CheckAdmission.
func (t TrialPublisher) trialSource(ctx context.Context, p *probe, task TrialTask) (string, string, error) {
	base := t.Target.Pull.Base
	tree, err := trialTree(ctx, p, t.root(), base)
	if err != nil {
		return "", "", err
	}
	entry := tree[task.File]
	if entry.Type != "blob" || entry.Mode != "100644" {
		return "", "", hostedHold("expected a regular non-executable trial document")
	}
	before, blob, err := trialBlob(ctx, p, t.root(), task.File, base)
	if err != nil || entry.SHA != blob || !strings.HasSuffix(before, "\n") || (t.Target.Journey == nil && strings.Contains(before, task.Paragraph)) || (t.Target.Journey != nil && contracts.SHA256([]byte(before)) != contracts.JourneyBefore) {
		return "", "", hostedHold("unexpected trial source")
	}
	return before, blob, nil
}

// OpenTrial creates a fresh ref, a single scoped commit and a ready PR.
// Never repeat a write. Only a lost PR reply can be recovered by exact readback.
func (t TrialPublisher) OpenTrial(ctx context.Context) (TrialOpenResult, error) {
	var empty TrialOpenResult
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	task, err := t.preflight(ctx, p)
	if err != nil {
		return empty, err
	}
	a := t.Target
	before, blob, err := t.trialSource(ctx, p, task)
	if err != nil {
		return empty, err
	}
	content := before + "\n" + task.Paragraph + "\n"
	message := fmt.Sprintf("Apply documentation request #%d", a.Issue)
	if a.Journey != nil {
		if !a.journeyReady() || !validJourneyAppend(before, t.JourneyContent) {
			return empty, hostedHold("journey candidate changed")
		}
		content = t.JourneyContent
		message = "Test the interrupted-publication journey mapping"
	} else if t.JourneyContent != "" {
		return empty, hostedHold("unexpected journey candidate")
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
	edit := map[string]string{"branch": t.branch(), "sha": blob, "message": message, "content": base64.StdEncoding.EncodeToString([]byte(content))}
	err = t.write(ctx, p, "contents", http.MethodPut, "/contents/"+task.File, edit, 200, &written)
	c := written.Commit
	if err != nil || len(c.Parents) != 1 || c.Parents[0].SHA != a.Pull.Base || c.SHA == a.Pull.Base || !revision.MatchString(c.SHA) {
		return empty, hostedHold("trial commit uncertain")
	}
	request := map[string]string{"base": a.Branch, "head": t.branch(), "title": fmt.Sprintf("Verify unattended documentation change for #%d", a.Issue), "body": fmt.Sprintf("Isolated qualification for #%d. Please verify the requested paragraph and the protected checks.", a.Issue)}
	if a.Journey != nil {
		request["title"] = message
		request["body"] = "Isolated #156 subscription trial. Check the positive control and duplicate mapping regression. This does not close the full journey issue."
	}
	var pr trialOpenReply
	t.Target.Pull.Head = c.SHA
	err = t.write(ctx, p, "pull_requests", http.MethodPost, "/pulls", request, 201, &pr)
	return t.finishTrialOpen(ctx, p, request, pr, err)
}

func (t TrialPublisher) finishTrialOpen(ctx context.Context, p *probe, request map[string]string, pr trialOpenReply, err error) (TrialOpenResult, error) {
	var empty TrialOpenResult
	a := t.Target
	lost := err == errPullReplyLost
	if err != nil && !lost {
		return empty, err
	}
	id := a.Pull
	if lost {
		// A list filtered by base or state could hide another PR for this branch.
		// Recover only an unambiguous identity, then inspect it independently.
		if pr != (trialOpenReply{}) {
			return empty, hostedHold("ambiguous trial PR response")
		}
		ids, _, reason := findDraft(ctx, p, t.root(), Target{Owner: a.Repository.Owner, HeadBranch: t.branch()})
		if reason != "" {
			return empty, hostedHold("trial PR inventory unconfirmed")
		}
		id.PullNumber, id.PullID = ids.Number, ids.ID
		if h, why := p.get(ctx, fmt.Sprintf("%s/pulls/%d", t.root(), ids.Number), &pr); why != "" || len(h.Values("Link")) != 0 {
			return empty, hostedHold("trial PR unavailable")
		}
	} else {
		id.PullNumber, id.PullID = pr.Number, pr.ID
	}
	if id.Validate() != nil || !matchesOpenReviewPull(pr.pull, a.Repository, a.Branch, id) ||
		pr.Head.Ref != t.branch() || pr.Author.ID != a.PublisherBotID || pr.Author.Type != "Bot" ||
		pr.Title != request["title"] || pr.Body != request["body"] {
		return empty, hostedHold("unexpected published trial")
	}
	return TrialOpenResult{Pull: id, Reconciled: lost}, nil
}

type trialMergeReply struct {
	Merged *bool  `json:"merged"`
	SHA    string `json:"sha"`
}

// TrialMergeResult describes a verified remote outcome, including whether
// the controller had to recover the merge revision from read-only evidence.
type TrialMergeResult struct {
	Revision   string
	Reconciled bool
}

func (t TrialPublisher) MergeTrial(ctx context.Context, digest string) (TrialMergeResult, error) {
	a := t.Target
	if !contracts.IsDigest(t.Evidence) || !contracts.IsDigest(digest) || a.Pull.Validate() != nil {
		return TrialMergeResult{}, hostedHold("missing decision")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	if _, err := t.preflight(ctx, p); err != nil {
		return TrialMergeResult{}, err
	}
	t.decision = digest
	var reply trialMergeReply
	path := fmt.Sprintf("/pulls/%d", a.Pull.PullNumber)
	err := t.write(ctx, p, "contents", http.MethodPut, path+"/merge", map[string]string{"sha": a.Pull.Head, "merge_method": "merge"}, 200, &reply)
	return t.finishTrialMerge(ctx, p, reply, err)
}

func (t TrialPublisher) finishTrialMerge(ctx context.Context, p *probe, reply trialMergeReply, err error) (TrialMergeResult, error) {
	ack, err := mergeAcknowledgment(reply, err)
	if err != nil {
		return TrialMergeResult{}, err
	}
	return t.confirmMergeOutcome(ctx, p, ack, time.Time{}, time.Time{})
}

// MergeAcknowledgment records only the transport outcome. It is never
// sufficient evidence of a merge, even when the response carries a revision.
type MergeAcknowledgment struct {
	Revision string `json:"revision,omitempty"`
	Lost     bool   `json:"lost"`
}

func mergeAcknowledgment(reply trialMergeReply, err error) (MergeAcknowledgment, error) {
	lost := err == errMergeReplyLost
	if !lost && (err != nil || reply.Merged == nil || !*reply.Merged || !revision.MatchString(reply.SHA)) {
		return MergeAcknowledgment{}, hostedHold("merge unconfirmed")
	}
	if lost && (reply.Merged != nil || reply.SHA != "") {
		return MergeAcknowledgment{}, hostedHold("ambiguous merge response")
	}
	return MergeAcknowledgment{Revision: reply.SHA, Lost: lost}, nil
}

func (t TrialPublisher) confirmMergeOutcome(ctx context.Context, p *probe, ack MergeAcknowledgment, from, until time.Time) (TrialMergeResult, error) {
	if ack.Lost != (ack.Revision == "") {
		return TrialMergeResult{}, hostedHold("invalid merge acknowledgment")
	}
	confirmed, err := t.confirmTrialMergeDuring(ctx, p, ack.Revision, from, until)
	if err != nil {
		return TrialMergeResult{}, err
	}
	return TrialMergeResult{Revision: confirmed, Reconciled: ack.Lost}, nil
}

// An uncertain result must never replay the PUT.
func (t TrialPublisher) confirmTrialMergeDuring(ctx context.Context, p *probe, merged string, from, until time.Time) (string, error) {
	a := t.Target
	valid := func(sha string) bool {
		return len(sha) == len(a.Pull.Head) && revision.MatchString(sha) && sha != a.Pull.Base && sha != a.Pull.Head
	}
	if merged != "" && !valid(merged) {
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
		(merged != "" && pr.MergeCommit != "" && pr.MergeCommit != merged) {
		return "", hostedHold("merged PR outcome differs")
	}

	if !from.IsZero() || !until.IsZero() {
		if from.IsZero() || until.IsZero() || until.Before(from) || pr.MergedAt.Before(from.Truncate(time.Second)) || pr.MergedAt.After(until) {
			return "", hostedHold("merge outside the reserved window")
		}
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
		// Only a lost transport reply leaves the expected revision empty.
		// Never use a timeline value in a path before checking its format.
		if merged == "" {
			if !valid(event.Commit) {
				return "", hostedHold("merge event differs")
			}
			if pr.MergeCommit != "" && pr.MergeCommit != event.Commit {
				return "", hostedHold("merged PR outcome differs")
			}
			merged = event.Commit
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
	if _, _, err = t.trialSource(ctx, p, task); err != nil {
		return err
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
