package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// GitHub exposes no expectedHeadOid on this mutation. Bind the node to the
// REST identity before dispatch, check the response, then independently re-read
// the ready PR. No response or mutation ID grants permission to retry.
const markReadyMutation = "mutation Ready($input:MarkPullRequestReadyForReviewInput!){markPullRequestReadyForReview(input:$input){clientMutationId pullRequest{id number isDraft state baseRefOid headRefOid}}}"

type readyMutation struct {
	Intent            TrialWriteIntent
	Node, Nonce, Body string
}

func (t TrialPublisher) readyPlan(ci DraftCI, marker, node string) (readyMutation, error) {
	a := t.Target
	scope := t.WriteScope()
	if !validRepairScope(scope) || a.Pull.Validate() != nil || a.Pull != ci.Pull || a.Branch != TrialBase || a.Strategy != "merge" || a.Directory != "docs/trials" || a.PublisherBotID == 0 || t.Installation.AppID == a.Profiles.Code.AppID ||
		!contracts.IsDigest(marker) || !contracts.IsDigest(ci.PublicationSHA256) || !contracts.IsDigest(ci.ChecksSHA256) || ci.Failure != (contracts.DraftRepairFeedback{}) || node == "" || len(node) > 256 || strings.ContainsAny(node, " \t\r\n\x00") {
		return readyMutation{}, hostedHold("ready requires the exact green draft")
	}
	nonce, err := contracts.Digest(struct {
		Scope  TrialWriteScope
		CI     DraftCI
		Marker string
	}{scope, ci, marker})
	if err != nil {
		return readyMutation{}, err
	}
	raw, err := json.Marshal(map[string]any{"query": markReadyMutation, "variables": map[string]any{"input": map[string]string{"pullRequestId": node, "clientMutationId": nonce}}}, json.Deterministic(true))
	if err != nil {
		return readyMutation{}, err
	}
	return readyMutation{Intent: TrialWriteIntent{Operation: "ready", TrialWriteScope: scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: contracts.SHA256(raw)}, Node: node, Nonce: nonce, Body: string(raw)}, nil
}

func (t TrialPublisher) readReadyPlan(ctx context.Context, p *probe, ci DraftCI, marker string, draft bool) (readyMutation, error) {
	var pr struct {
		pull
		Node   string     `json:"node_id"`
		Title  string     `json:"title"`
		Body   string     `json:"body"`
		Author appAccount `json:"user"`
	}
	a := t.Target
	path := fmt.Sprintf("%s/pulls/%d", t.root(), a.Pull.PullNumber)
	expected := Target{DraftID: a.Pull.PullID, DraftNumber: a.Pull.PullNumber, RepositoryID: a.Repository.ID, HeadRepositoryID: a.Repository.ID, BaseBranch: a.Branch, HeadBranch: t.branch(), BaseSHA: a.Pull.Base, HeadSHA: a.Pull.Head}
	if _, why := p.get(ctx, path, &pr); why != "" || pr.State != "open" || pr.Merged == nil || *pr.Merged || pr.Draft == nil || *pr.Draft != draft || expected.matchPull(pr.pull, false) != "" || pr.Title != repairTitle || pr.Body != repairMarker(marker) || pr.Author.ID != a.PublisherBotID || pr.Author.Type != "Bot" {
		return readyMutation{}, hostedHold("ready transition target changed")
	}
	return t.readyPlan(ci, marker, pr.Node)
}

func (m readyMutation) send(ctx context.Context, api *appScopeHTTP, token string) error {
	var reply struct {
		Errors []any `json:"errors"`
		Data   struct {
			Ready struct {
				Nonce string `json:"clientMutationId"`
				PR    struct {
					Node   string `json:"id"`
					Number uint64 `json:"number"`
					Draft  *bool  `json:"isDraft"`
					State  string `json:"state"`
					Base   string `json:"baseRefOid"`
					Head   string `json:"headRefOid"`
				} `json:"pullRequest"`
			} `json:"markPullRequestReadyForReview"`
		} `json:"data"`
	}
	_, _, why := api.request(ctx, http.MethodPost, "/graphql", token, m.Body, http.StatusOK, &reply)
	pr := reply.Data.Ready.PR
	if why != "" || len(reply.Errors) != 0 || reply.Data.Ready.Nonce != m.Nonce || pr.Node != m.Node || pr.Number != m.Intent.PullNumber || pr.State != "OPEN" || !appFalse(pr.Draft) || pr.Base != m.Intent.Base || pr.Head != m.Intent.Head {
		return hostedHold("ready response uncertain, reconcile without repeating the mutation")
	}
	return nil
}

// MarkRepairReady is limited to the isolated repair trial. The controller
// must supply a separate ready guard and an exclusive durable reservation.
func (t TrialPublisher) MarkRepairReady(ctx context.Context, e contracts.Enrollment, ci DraftCI, marker string) (AppScopeObservation, error) {
	var empty AppScopeObservation
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() || t.Reserve == nil || t.Guard == nil || t.JWT == nil || e.Delivery == nil || e.Delivery.FundedPublicTask || !contracts.PythonCheckPath(e.Delivery.File) || e.Validate(time.Now().UTC()) != nil {
		return empty, hostedHold("ready publisher unavailable")
	}
	p := &probe{origin: apiOrigin}
	a := t.Target
	if err := t.Guard(ctx); err != nil {
		return empty, err
	}
	current, err := ObserveDraftCI(ctx, a, e, ci.PublicationSHA256)
	if err != nil {
		return empty, err
	}
	if current != ci {
		return empty, hostedHold("draft checks changed before ready")
	}
	plan, err := t.readReadyPlan(ctx, p, ci, marker, true)
	if err != nil {
		return empty, err
	}
	target, err := t.repairPullTarget(e)
	if err != nil {
		return empty, err
	}
	if err := t.Guard(ctx); err != nil {
		return empty, err
	}
	jwt, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return empty, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	attempted := false
	app, err := withVerifiedRepositoryApp(ctx, target, t.Installation, "ready", "pull_requests", jwt, client, apiOrigin, apiVersion, time.Now, a.PublisherBotID, func(op context.Context, api *appScopeHTTP, token string, expiry time.Time) error {
		fresh, err := ObserveDraftCI(op, a, e, ci.PublicationSHA256)
		if err != nil {
			return err
		}
		if fresh != ci {
			return hostedHold("CI changed during ready preflight")
		}
		return t.reserveAndSendOriginal(op, plan.Intent, expiry, func() error {
			latest, err := t.readReadyPlan(op, p, ci, marker, true)
			if err != nil || latest != plan {
				return hostedHold("ready reservation no longer matches")
			}
			return t.guardedWrite(op, expiry, func() error { attempted = true; return plan.send(op, api, token) })
		})
	})
	if !attempted {
		app.State = "unconfirmed"
		if err == nil {
			err = hostedHold("ready dispatch not observed")
		}
	}
	if err != nil {
		return app, err
	}
	if app.State != "verified" || app.RevocationStatus != "revoked" {
		return app, hostedHold("ready publisher cleanup unconfirmed")
	}
	if err := t.Guard(ctx); err != nil {
		return app, err
	}
	if err := confirmOpenReviewPull(ctx, p, a.Repository, a.Branch, a.Strategy, a.Pull); err != nil {
		return app, err
	}
	after, err := t.readReadyPlan(ctx, p, ci, marker, false)
	if err != nil || after != plan || e.Validate(time.Now().UTC()) != nil {
		return app, hostedHold("ready result requires reconciliation")
	}
	return app, t.Guard(ctx)
}

func (t TrialPublisher) repairPullTarget(e contracts.Enrollment) (Target, error) {
	a := t.Target
	var empty Target
	if e.Delivery == nil {
		return empty, hostedHold("missing repair delivery")
	}
	pin, err := contracts.Digest(e)
	if err != nil {
		return empty, err
	}
	check := e.Delivery.RepairGrant.Check
	target := Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: pin, Owner: a.Repository.Owner, Repository: a.Repository.Name, RepositoryID: a.Repository.ID, HeadRepositoryID: a.Repository.ID, BaseBranch: a.Branch, BaseSHA: a.Pull.Base, HeadBranch: t.branch(), HeadSHA: a.Pull.Head, DraftID: a.Pull.PullID, DraftNumber: a.Pull.PullNumber, CheckName: check.Name, CheckAppID: check.AppID, Deadline: e.ExpiresAt}
	if err := target.validateTarget(e); err != nil {
		return empty, err
	}
	return target, nil
}
