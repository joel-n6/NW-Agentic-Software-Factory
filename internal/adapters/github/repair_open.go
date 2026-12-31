package github

import (
	"context"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// OpenRepairDraft can only create a draft on an already published first
// handoff. The caller provides the separate authority check and exclusive
// reservation. Even a successful response requires independent readback.
func (t TrialPublisher) OpenRepairDraft(ctx context.Context, e contracts.Enrollment, intent TrialWriteIntent, marker string) (AppScopeObservation, error) {
	var empty AppScopeObservation
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() || t.JWT == nil || t.Guard == nil || t.Reserve == nil {
		return empty, hostedHold("repair draft publisher unavailable")
	}
	p := &probe{origin: apiOrigin}
	target, body, err := t.repairDraftPreflight(ctx, p, e, intent, marker, time.Now)
	if err != nil {
		return empty, err
	}
	jwt, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return empty, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	attempted := false
	app, err := withAppScope(ctx, e, target, t.Installation, "draft", jwt, client, apiOrigin, apiVersion, time.Now, t.Target.PublisherBotID,
		func(op context.Context, api *appScopeHTTP, token string, expiry time.Time) error {
			if _, _, err := t.repairDraftPreflight(op, p, e, intent, marker, time.Now); err != nil {
				return err
			}
			return t.reserveAndSendOriginal(op, intent, expiry, func() error {
				attempted = true
				var hint pullIdentity
				_, _, why := api.request(op, http.MethodPost, t.root()+"/pulls", token, string(body), http.StatusCreated, &hint)
				if why != "" || hint.ID == 0 || hint.Number == 0 {
					return errPullReplyLost
				}
				return nil
			})
		})
	if !attempted {
		app.State = "unconfirmed"
		if err == nil {
			err = hostedHold("repair draft dispatch not observed")
		}
	}
	return app, err
}

func (t TrialPublisher) reserveAndSendOriginal(ctx context.Context, intent TrialWriteIntent, expiry time.Time, send func() error) error {
	if err := t.Reserve(intent); err != nil {
		return err
	}
	return t.guardedWrite(ctx, expiry, send)
}

func (t TrialPublisher) originalPreflight(ctx context.Context, p *probe, e contracts.Enrollment, i TrialWriteIntent, marker string, now func() time.Time) (Target, []byte, error) {
	var empty Target
	a := t.Target
	raw, err := RepairDraftBody(i.TrialWriteScope, marker)
	if err != nil || i.TrialWriteScope != t.WriteScope() || i.Operation != "draft" || i.PullNumber != 0 || i.RequestSHA256 != contracts.SHA256(raw) ||
		a.Branch != TrialBase || a.Strategy != "merge" || a.Directory != "docs/trials" || a.PublisherBotID == 0 || a.Submitter.Validate() != nil || a.Pull.Scope != e.Scope || a.Pull.Head != i.Head || a.Pull.PullNumber != 0 || a.Pull.PullID != 0 ||
		t.Installation.AppID == a.Profiles.Code.AppID || e.Delivery == nil || e.Delivery.FundedPublicTask || !contracts.PythonCheckPath(e.Delivery.File) || e.Validate(now().UTC()) != nil || t.Guard == nil {
		return empty, nil, hostedHold("unconfirmed original draft scope")
	}
	g := e.Delivery.RepairGrant
	digest, err := contracts.Digest(e)
	if err != nil || g.Validate() != nil || g.Repository != i.Repository || g.Issue != i.Issue || g.CriteriaSHA256 != i.Criteria {
		return empty, nil, hostedHold("unconfirmed draft grant")
	}
	target := Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: digest, Owner: i.Repository.Owner, Repository: i.Repository.Name, RepositoryID: i.Repository.ID, HeadRepositoryID: i.Repository.ID, BaseBranch: TrialBase, HeadBranch: i.Branch, BaseSHA: i.Base, HeadSHA: i.Head, CheckName: g.Check.Name, CheckAppID: g.Check.AppID, Deadline: e.ExpiresAt}
	if target.validateTarget(e) != nil || t.Guard(ctx) != nil {
		return empty, nil, hostedHold("draft admission changed")
	}
	if _, err := readTrustedIssue(ctx, p, a); err != nil {
		return empty, nil, err
	}
	if err := confirmReviewBase(ctx, p, a.Repository, a.Branch, a.Strategy, a.Pull); err != nil {
		return empty, nil, err
	}
	rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, t.root(), TrialBase)
	if err != nil || !delegatedRules(rules, a.Profiles) {
		return empty, nil, hostedHold("draft protections changed")
	}
	checks := delegatedChecks(a.Profiles)
	eligible := false
	for _, c := range checks[:4] {
		if c == g.Check {
			eligible = true
		}
	}
	if !eligible {
		return empty, nil, hostedHold("repair producer is not required CI")
	}
	if err := checkUnusedDraftHead(ctx, p, t.root(), target); err != nil {
		return empty, nil, err
	}
	return target, raw, nil
}

func (t TrialPublisher) repairDraftPreflight(ctx context.Context, p *probe, e contracts.Enrollment, i TrialWriteIntent, marker string, now func() time.Time) (Target, []byte, error) {
	var empty Target
	target, raw, err := t.originalPreflight(ctx, p, e, i, marker, now)
	if err != nil {
		return empty, nil, err
	}
	a := t.Target
	var commit struct {
		SHA     string            `json:"sha"`
		Parents []stagedGitObject `json:"parents"`
		Files   []delegatedFile   `json:"files"`
	}
	if h, why := p.get(ctx, t.root()+"/commits/"+i.Head, &commit); why != "" || len(h.Values("Link")) != 0 || commit.SHA != i.Head || len(commit.Parents) != 1 || commit.Parents[0].SHA != i.Base || !repairFiles(e.Delivery.File)(a.Directory, len(commit.Files), commit.Files) {
		return empty, nil, hostedHold("original draft commit differs")
	}
	if readDraftBranch(ctx, p, t.root(), i.Branch, i.Head).State != "matches_intent" || ctx.Err() != nil || e.Validate(now().UTC()) != nil || t.Guard(ctx) != nil {
		return empty, nil, hostedHold("draft branch or admission changed")
	}
	return target, raw, nil
}
