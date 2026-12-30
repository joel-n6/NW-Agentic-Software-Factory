package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RepairMergePlan pins the exact readback reconciled by the controller.
// Neither a check name nor a later successful rerun can replace a receipt.
type RepairMergePlan struct {
	Window   RepairReviewWindow `json:"window"`
	Decision string             `json:"decision"`
	Observed RepairReviewState  `json:"observed"`
}

func (t TrialPublisher) checkRepairMerge(ctx context.Context, p *probe, plan RepairMergePlan) error {
	a := t.Target
	w := plan.Window
	if t.Guard == nil || a.Repair == nil || a.Repair.Publisher != t.Installation || a.Repair.StatementFor == nil ||
		a.Branch != TrialBase || a.Strategy != "merge" || a.Pull != w.CI.Pull || a.Pull != plan.Observed.Pull ||
		!contracts.IsDigest(plan.Decision) || !contracts.IsDigest(plan.Observed.Proof) || w.First != plan.Observed.First ||
		w.Reserved.Before(a.Repair.IssuedAt) || w.Reserved.After(reviewNow(p)) || w.Ready.At.Before(w.Reserved.Truncate(time.Second)) {
		return hostedHold("repair merge scope differs")
	}
	if err := t.Guard(ctx); err != nil {
		return err
	}
	live, err := observeRepairReview(ctx, p, a)
	if err != nil {
		return err
	}
	if live.First != w.First || live.CI != w.CI.ChecksSHA256 || live.Proof != plan.Observed.Proof || !live.References.Valid() {
		return hostedHold("repair review changed")
	}
	ready := live.Ready
	ready.Intent = w.Ready.Intent
	if ready != w.Ready {
		return hostedHold("repair ready transition changed")
	}
	for _, check := range live.Published {
		if check.ID == 0 {
			return hostedHold("missing repair service check")
		}
	}
	expected, err := contracts.Digest(plan.Observed)
	if err != nil {
		return err
	}
	actual, err := contracts.Digest(live)
	if err != nil || actual != expected {
		return hostedHold("repair review receipts changed")
	}
	decision, err := a.Repair.StatementFor(live.Proof)
	if err != nil || decision != plan.Decision {
		return hostedHold("repair service decision changed")
	}
	mutation, err := t.readReadyPlan(ctx, p, w.CI, w.Marker, false)
	if err != nil || mutation.Intent != w.Ready.Intent {
		return hostedHold("repair PR identity changed")
	}
	if err := t.Guard(ctx); err != nil {
		return err
	}
	if contracts.ValidateEpoch(a.Repair.Epoch, a.Repair.IssuedAt, a.Repair.ExpiresAt, reviewNow(p)) != nil {
		return hostedHold("repair merge expired")
	}
	return ctx.Err()
}

func repairMergeBody(id contracts.ReviewPullIdentity) ([]byte, error) {
	if id.Validate() != nil {
		return nil, hostedHold("invalid merge target")
	}
	return json.Marshal(map[string]string{"sha": id.Head, "merge_method": "merge"}, json.Deterministic(true))
}

// Only the dedicated publisher can issue the conditional PUT. Reserve before
// final readback so a slow journal sync cannot invalidate a previous check.
func (t TrialPublisher) dispatchRepairMerge(ctx context.Context, plan RepairMergePlan, expires time.Time, confirm func(context.Context) error, send func(string) error) error {
	id := t.Target.Pull
	if t.Reserve == nil || t.Guard == nil || confirm == nil || send == nil || id != plan.Window.CI.Pull {
		return hostedHold("missing merge controls")
	}
	raw, err := repairMergeBody(id)
	if err != nil {
		return err
	}
	intent := TrialWriteIntent{Operation: "merge", TrialWriteScope: t.WriteScope(), Head: id.Head, PullNumber: id.PullNumber, RequestSHA256: contracts.SHA256(raw)}
	if err := t.Guard(ctx); err != nil {
		return err
	}
	if err := t.Reserve(intent); err != nil {
		return err
	}
	if err := confirm(ctx); err != nil {
		return err
	}
	return t.guardedWrite(ctx, expires, func() error { return send(string(raw)) })
}

// SubmitRepairMerge returns after publisher cleanup. The caller must persist
// this response and close the reader before verifying the outcome separately.
func (t TrialPublisher) SubmitRepairMerge(ctx context.Context, e contracts.Enrollment, plan RepairMergePlan) (MergeAcknowledgment, AppScopeObservation, error) {
	var empty MergeAcknowledgment
	var none AppScopeObservation
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	a := t.Target
	if !ok || reader.service == nil || reader.root != t.root() || t.Reserve == nil || t.JWT == nil || a.Repair == nil || e.Delivery == nil || e.Delivery.FundedPublicTask || e.Delivery.File != contracts.RepairTrialFile || e.Validate(time.Now().UTC()) != nil {
		return empty, none, hostedHold("repair merge unavailable")
	}
	g := e.Delivery.RepairGrant
	if g.Validate() != nil || g.Repository != a.Repository || g.Issue != a.Issue || g.CriteriaSHA256 != a.Criteria || g.Check != a.Repair.Check || e.Delivery.TaskSHA256 != a.Repair.Task || e.Scope != a.Pull.Scope || e.BaseRevision != a.Pull.Base {
		return empty, none, hostedHold("repair merge enrollment changed")
	}
	target, err := t.repairPullTarget(e)
	if err != nil {
		return empty, none, err
	}
	deadline := e.ExpiresAt
	if a.Repair.ExpiresAt.Before(deadline) {
		deadline = a.Repair.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	p := &probe{origin: apiOrigin}
	confirm := func(ctx context.Context) error { return t.checkRepairMerge(ctx, p, plan) }
	if err := confirm(ctx); err != nil {
		return empty, none, err
	}
	jwt, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return empty, none, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	var reply trialMergeReply
	path := fmt.Sprintf("/pulls/%d/merge", a.Pull.PullNumber)
	attempted := false
	app, err := withVerifiedRepositoryApp(ctx, target, t.Installation, "merge", "contents", jwt, client, apiOrigin, apiVersion, time.Now, a.PublisherBotID, func(op context.Context, api *appScopeHTTP, token string, expiry time.Time) error {
		return t.dispatchRepairMerge(op, plan, expiry, confirm, func(raw string) error {
			attempted = true
			_, code, why := api.request(op, http.MethodPut, t.root()+path, token, raw, http.StatusOK, &reply)
			return t.trialResponse(http.MethodPut, path, code, why)
		})
	})
	if !attempted {
		app.State = "unconfirmed"
		if err == nil {
			err = hostedHold("merge dispatch not observed")
		}
		return empty, app, err
	}
	if app.State != "verified" || app.RevocationStatus != "revoked" {
		return empty, app, hostedHold("repair merge cleanup unconfirmed")
	}
	result, err := mergeAcknowledgment(reply, err)
	return result, app, err
}

// ReadRepairMerge performs only an independent authenticated read. It does
// not need the publisher signer, a reservation callback or an open PR.
func (t TrialPublisher) ReadRepairMerge(ctx context.Context, ack MergeAcknowledgment, from, until time.Time) (TrialMergeResult, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	a := t.Target
	if !ok || reader.service == nil || reader.root != t.root() || t.JWT != nil || t.Reserve != nil ||
		a.Repair == nil || a.Repair.Publisher != t.Installation || a.PublisherBotID == 0 || a.Branch != TrialBase || a.Strategy != "merge" ||
		!validRepairScope(t.WriteScope()) || a.Pull.Validate() != nil || from.IsZero() || until.IsZero() || until.Before(from) || from.Before(a.Repair.IssuedAt) || !until.Before(a.Repair.ExpiresAt) || until.After(time.Now()) {
		return TrialMergeResult{}, hostedHold("missing independent merge readback scope")
	}
	return t.confirmMergeOutcome(ctx, &probe{origin: apiOrigin}, ack, from, until)
}

// RepairMergeIntent binds the fixed PUT body to the admitted trial.
func RepairMergeIntent(scope TrialWriteScope, id contracts.ReviewPullIdentity) (TrialWriteIntent, error) {
	raw, err := repairMergeBody(id)
	if err != nil || !validRepairScope(scope) || scope.Base != id.Base {
		return TrialWriteIntent{}, hostedHold("invalid repair merge scope")
	}
	return TrialWriteIntent{Operation: "merge", TrialWriteScope: scope, Head: id.Head, PullNumber: id.PullNumber, RequestSHA256: contracts.SHA256(raw)}, nil
}
