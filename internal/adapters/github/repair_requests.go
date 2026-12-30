package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RepairReviewWindow identifies the ready transition that followed the
// independent draft CI observation. Reconcile it before each request.
type RepairReviewWindow struct {
	CI       DraftCI      `json:"ci"`
	Marker   string       `json:"marker"`
	First    string       `json:"first"`
	Reserved time.Time    `json:"reserved"`
	Ready    ReadyReceipt `json:"ready"`
}

// Done only means no more requests are needed. Neither a comment nor an
// automatic summary provides authority to publish a review check.
type RepairRequestStatus struct {
	Ready              ReadyReceipt
	CodeAt, SecurityAt time.Time
	Next               TrialWriteIntent
	Done               bool
}

func repairComment(operation string) (string, error) {
	var body string
	switch operation {
	case "request-code":
		body = codeRequest
	case "request-security":
		body = securityRequest
	default:
		return "", hostedHold("unknown review operation")
	}
	raw, err := json.Marshal(map[string]string{"body": body}, json.Deterministic(true))
	return string(raw), err
}

func (t TrialPublisher) selectRepairRequest(history repairHistory) (RepairRequestStatus, error) {
	var empty RepairRequestStatus
	events := make([]hostedEvent, len(history.events))
	for i, event := range history.events {
		events[i] = event.hostedEvent
	}
	body, done, err := t.Target.nextRequest(events)
	if err != nil {
		return empty, err
	}
	status := RepairRequestStatus{Ready: history.ReadyReceipt, Done: done}
	status.CodeAt, status.SecurityAt = t.requestTimes(history)
	if body == "" {
		return status, nil
	}
	var op string
	switch body {
	case codeRequest:
		if history.CodeRequest != 0 || history.SecurityRequest != 0 {
			return empty, hostedHold("unexpected code request order")
		}
		op = "request-code"
	case securityRequest:
		if history.SecurityRequest != 0 {
			return empty, hostedHold("duplicate security request")
		}
		op = "request-security"
	default:
		return empty, hostedHold("unknown review request")
	}
	status.Next, err = RepairRequestIntent(history.Intent, op)
	if err != nil {
		return empty, err
	}
	return status, nil
}

// RepairRequestIntent reconstructs the only two accepted request bodies
// from the ready reservation, including after the response was lost.
func RepairRequestIntent(ready TrialWriteIntent, op string) (TrialWriteIntent, error) {
	raw, err := repairComment(op)
	if err != nil || ready.Operation != "ready" {
		return TrialWriteIntent{}, hostedHold("unsupported request intent")
	}
	ready.Operation = op
	ready.RequestSHA256 = contracts.SHA256([]byte(raw))
	return ready, nil
}

// InspectRepairRequests derives eligibility from the very same authenticated
// timeline used to establish the publisher, commit order and ready event.
func (t TrialPublisher) InspectRepairRequests(ctx context.Context, e contracts.Enrollment, w RepairReviewWindow) (RepairRequestStatus, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() || t.Guard == nil {
		return RepairRequestStatus{}, hostedHold("independent request reader unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return t.inspectRepairRequests(ctx, &probe{origin: apiOrigin}, e, w, time.Now)
}

func (t TrialPublisher) inspectRepairRequests(ctx context.Context, p *probe, e contracts.Enrollment, w RepairReviewWindow, now func() time.Time) (RepairRequestStatus, error) {
	h, err := t.readRepairHistory(ctx, p, e, w.CI, w.Marker, w.First, w.Ready.Intent, w.Reserved, now)
	if err != nil {
		return RepairRequestStatus{}, err
	}
	if h.Event != w.Ready.Event || !h.At.Equal(w.Ready.At) || w.Ready.CodeRequest != 0 && w.Ready.CodeRequest != h.CodeRequest || w.Ready.SecurityRequest != 0 && w.Ready.SecurityRequest != h.SecurityRequest {
		return RepairRequestStatus{}, hostedHold("ready history changed")
	}
	return t.selectRepairRequest(h)
}

// SendRepairRequest performs at most one exact comment write. The caller
// journals the dispatch and confirms its ID through an independent read,
// including when the response is lost. No caller-provided text is posted.
func (t TrialPublisher) SendRepairRequest(ctx context.Context, e contracts.Enrollment, w RepairReviewWindow, want RepairRequestStatus) (AppScopeObservation, error) {
	var empty AppScopeObservation
	if t.JWT == nil || t.Reserve == nil || want.Done {
		return empty, hostedHold("request publisher unavailable")
	}
	inspect := func(ctx context.Context) (RepairRequestStatus, error) { return t.InspectRepairRequests(ctx, e, w) }
	if err := confirmRequest(ctx, want, inspect); err != nil {
		return empty, err
	}
	target, err := t.repairPullTarget(e)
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
	app, err := withVerifiedRepositoryApp(ctx, target, t.Installation, want.Next.Operation, "pull_requests", jwt, client, apiOrigin, apiVersion, time.Now, t.Target.PublisherBotID, func(op context.Context, api *appScopeHTTP, token string, expiry time.Time) error {
		return t.sendConfirmedRequest(op, want, inspect, expiry, func(raw string) error {
			attempted = true
			return t.dispatchRepairComment(op, api, token, raw)
		})
	})
	if !attempted {
		app.State = "unconfirmed"
		if err == nil {
			err = hostedHold("request dispatch not observed")
		}
	}
	return app, trialWriteOutcome(app, err)
}

type inspectRequest func(context.Context) (RepairRequestStatus, error)

func confirmRequest(ctx context.Context, want RepairRequestStatus, inspect inspectRequest) error {
	got, err := inspect(ctx)
	if err != nil {
		return err
	}
	if got != want || want.Done || want.Next.Operation == "" {
		return errReviewMoved
	}
	return ctx.Err()
}
func (t TrialPublisher) sendConfirmedRequest(ctx context.Context, want RepairRequestStatus, inspect inspectRequest, expiry time.Time, send func(string) error) error {
	if err := confirmRequest(ctx, want, inspect); err != nil {
		return err
	}
	raw, err := repairComment(want.Next.Operation)
	if err != nil || contracts.SHA256([]byte(raw)) != want.Next.RequestSHA256 {
		return hostedHold("request content mismatch")
	}
	return t.reserveAndSendOriginal(ctx, want.Next, expiry, func() error { return send(raw) })
}
func (t TrialPublisher) dispatchRepairComment(ctx context.Context, api *appScopeHTTP, token, raw string) error {
	path := fmt.Sprintf("/issues/%d/comments", t.Target.Pull.PullNumber)
	var ack hostedEvent
	_, code, why := api.request(ctx, http.MethodPost, t.root()+path, token, raw, http.StatusCreated, &ack)
	if err := t.trialResponse(http.MethodPost, path, code, why); err != nil {
		return err
	}
	expected, err := json.Marshal(map[string]string{"body": ack.Body}, json.Deterministic(true))
	if err != nil || string(expected) != raw || ack.ID == 0 || ack.User.ID != t.Target.PublisherBotID || ack.User.Type != "Bot" || ack.App.ID != t.Installation.AppID || ack.Created.IsZero() || !ack.Created.Equal(ack.Updated) || ack.URL != fmt.Sprintf("https://github.com/%s/%s/pull/%d#issuecomment-%d", t.Target.Repository.Owner, t.Target.Repository.Name, t.Target.Pull.PullNumber, ack.ID) {
		return hostedHold("repair review request unconfirmed")
	}
	return nil
}

// RepairRequestChanged is a pre-reservation eligibility change only.
func RepairRequestChanged(err error) bool { return err == errReviewMoved }

func (t TrialPublisher) requestTimes(history repairHistory) (code, security time.Time) {
	for _, ev := range history.events {
		if ev.Event != "commented" || ev.ID == 0 || ev.User.ID != t.Target.PublisherBotID || ev.App.ID != t.Installation.AppID {
			continue
		}
		switch ev.ID {
		case history.CodeRequest:
			code = ev.Created.UTC()
		case history.SecurityRequest:
			security = ev.Created.UTC()
		}
	}
	return code, security
}
