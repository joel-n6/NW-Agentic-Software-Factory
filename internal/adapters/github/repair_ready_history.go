package github

import (
	"context"
	"fmt"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type readyEvent struct {
	hostedEvent
	Actor  appAccount `json:"actor"`
	Commit string     `json:"commit_id"`
}

// ReadyReceipt is a reconciliation result, never a code or security approval.
type ReadyReceipt struct {
	Intent          TrialWriteIntent `json:"intent"`
	Event           uint64           `json:"event,string"`
	At              time.Time        `json:"at"`
	CodeRequest     uint64           `json:"code_request,string,omitempty"`
	SecurityRequest uint64           `json:"security_request,string,omitempty"`
}

// ReconcileRepairReady never repeats the mutation. The authenticated reader
// must find the publisher's event on the original linear commit sequence.
func (t TrialPublisher) ReconcileRepairReady(ctx context.Context, e contracts.Enrollment, ci DraftCI, marker, first string, intent TrialWriteIntent, reserved time.Time) (ReadyReceipt, error) {
	var empty ReadyReceipt
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() || t.Guard == nil {
		return empty, hostedHold("independent ready reader unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return t.reconcileReady(ctx, &probe{origin: apiOrigin}, e, ci, marker, first, intent, reserved, time.Now)
}

func (t TrialPublisher) reconcileReady(ctx context.Context, p *probe, e contracts.Enrollment, ci DraftCI, marker, first string, intent TrialWriteIntent, reserved time.Time, now func() time.Time) (ReadyReceipt, error) {
	history, err := t.readRepairHistory(ctx, p, e, ci, marker, first, intent, reserved, now)
	return history.ReadyReceipt, err
}

type repairHistory struct {
	ReadyReceipt
	events []readyEvent
}

func (t TrialPublisher) readRepairHistory(ctx context.Context, p *probe, e contracts.Enrollment, ci DraftCI, marker, first string, intent TrialWriteIntent, reserved time.Time, now func() time.Time) (repairHistory, error) {
	var empty repairHistory
	a := t.Target
	if e.Delivery == nil || e.Delivery.FundedPublicTask || !contracts.PythonCheckPath(e.Delivery.File) || e.Validate(now().UTC()) != nil || reserved.Before(e.IssuedAt) || reserved.After(now()) || ci.Pull.Scope != e.Scope || ci.Pull.Base != e.BaseRevision || !revision.MatchString(first) || first == ci.Pull.Base || len(first) != len(ci.Pull.Head) {
		return empty, hostedHold("invalid ready enrollment")
	}
	g := e.Delivery.RepairGrant
	if g.Validate() != nil || g.Repository != a.Repository || g.Issue != a.Issue || g.CriteriaSHA256 != a.Criteria || a.Submitter.Validate() != nil {
		return empty, hostedHold("ready grant mismatch")
	}
	confirm := func() error {
		if err := t.Guard(ctx); err != nil {
			return err
		}
		if err := confirmOpenReviewPull(ctx, p, a.Repository, a.Branch, a.Strategy, a.Pull); err != nil {
			return err
		}
		plan, err := t.readReadyPlan(ctx, p, ci, marker, false)
		if err != nil || plan.Intent != intent {
			return hostedHold("ready PR differs from the reserved transition")
		}
		return nil
	}
	if err := confirm(); err != nil {
		return empty, err
	}
	_, runs, err := delegatedInventory(ctx, p, a, t.root(), repairFiles(e.Delivery.File))
	if err != nil {
		return empty, err
	}
	target := Target{DraftID: a.Pull.PullID, DraftNumber: a.Pull.PullNumber, RepositoryID: a.Repository.ID, HeadRepositoryID: a.Repository.ID, BaseBranch: a.Branch, HeadBranch: t.branch(), BaseSHA: a.Pull.Base, HeadSHA: a.Pull.Head}
	var events []readyEvent
	path := fmt.Sprintf("%s/issues/%d/timeline?per_page=100", t.root(), a.Pull.PullNumber)
	if h, why := p.get(ctx, path, &events); why != "" || len(h.Values("Link")) != 0 || len(events) >= 100 {
		return empty, hostedHold("incomplete ready history")
	}
	result, err := t.readyHistory(events, first, intent, reserved, now())
	if err != nil {
		return empty, err
	}
	runs, err = readyCIRuns(a, target, runs, result.At, now())
	if err != nil {
		return empty, err
	}
	failed, digest, err := draftInventory(a, target, g.Check, runs, e.IssuedAt.Truncate(time.Second), now())
	if err != nil || failed.ID != 0 || digest != ci.ChecksSHA256 {
		return empty, hostedHold("ready CI inventory changed")
	}
	if err := confirm(); err != nil {
		return empty, err
	}
	if ctx.Err() != nil || e.Validate(now().UTC()) != nil || t.Guard(ctx) != nil {
		return empty, hostedHold("ready enrollment changed")
	}
	return repairHistory{result, events}, nil
}

func (t TrialPublisher) readyHistory(events []readyEvent, first string, intent TrialWriteIntent, reserved, now time.Time) (ReadyReceipt, error) {
	var empty ReadyReceipt
	a := t.Target
	proof := ReadyReceipt{Intent: intent}
	parent := a.Pull.Base
	pending := []string{first}
	if first != a.Pull.Head {
		pending = append(pending, a.Pull.Head)
	}
	for _, ev := range events {
		switch ev.Event {
		case "committed":
			if len(pending) == 0 || len(ev.Parents) != 1 || ev.Parents[0].SHA != parent || ev.SHA != pending[0] {
				return empty, hostedHold("unexpected ready commit")
			}
			parent, pending = ev.SHA, pending[1:]
		case "ready_for_review":
			if proof.Event != 0 || len(pending) != 0 || ev.ID == 0 || ev.Actor.ID != a.PublisherBotID || ev.Actor.Type != "Bot" || ev.Created.Before(reserved.Truncate(time.Second)) || ev.Created.After(now) || ev.Commit != "" && ev.Commit != a.Pull.Head || ev.App.ID != 0 && ev.App.ID != t.Installation.AppID {
				return empty, hostedHold("ready event not attributable to the exact publisher and head")
			}
			proof.Event, proof.At = ev.ID, ev.Created.UTC()
		case "commented":
			if proof.Event == 0 || ev.Created.Before(proof.At) || ev.Created.After(now) || ev.User.Type != "Bot" || ev.ID == 0 || ev.URL != fmt.Sprintf("https://github.com/%s/%s/pull/%d#issuecomment-%d", a.Repository.Owner, a.Repository.Name, a.Pull.PullNumber, ev.ID) {
				return empty, hostedHold("unexpected discussion during ready transition")
			}
			if ev.User.ID == connectorBot && ev.App.ID == connectorApp {
				if ev.Body == codeRequest || ev.Body == securityRequest {
					return empty, hostedHold("request lacks publisher attribution")
				}
				continue
			}
			if ev.User.ID != a.PublisherBotID || ev.App.ID != t.Installation.AppID || !ev.Created.Equal(ev.Updated) {
				return empty, hostedHold("unconfirmed request author")
			}
			switch {
			case ev.Body == codeRequest && proof.CodeRequest == 0 && proof.SecurityRequest == 0:
				proof.CodeRequest = ev.ID
			case ev.Body == securityRequest && proof.SecurityRequest == 0 && proof.CodeRequest != ev.ID:
				proof.SecurityRequest = ev.ID
			default:
				return empty, hostedHold("ambiguous review requests")
			}
		case "base_ref_changed", "base_ref_deleted", "head_ref_changed", "head_ref_force_pushed", "base_ref_force_pushed", "head_ref_deleted", "head_ref_restored", "convert_to_draft", "closed", "reopened", "merged", "reviewed", "comment_deleted":
			return empty, hostedHold("ready history requires inspection")
		}
	}
	if proof.Event == 0 || len(pending) != 0 {
		return empty, hostedHold("ready transition unconfirmed")
	}
	return proof, nil
}
