package github

import (
	"context"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func matchingTrialRefs(issue uint64) string {
	return "/git/matching-refs/heads/" + trialBranch(issue)
}

// FirstBranchIntent binds the empty lease to the exact planned draft and
// handoff marker. This intent cannot authorize the separate pull request.
func FirstBranchIntent(draft TrialWriteIntent, marker string) (TrialWriteIntent, error) {
	body, err := RepairDraftBody(draft.TrialWriteScope, marker)
	if err != nil || draft.Operation != "draft" || draft.PullNumber != 0 || draft.RequestSHA256 != contracts.SHA256(body) ||
		!revision.MatchString(draft.Head) || draft.Head == draft.Base || len(draft.Head) != len(draft.Base) {
		return TrialWriteIntent{}, hostedHold("invalid first branch intent")
	}
	digest, err := contracts.Digest(draft)
	if err != nil {
		return TrialWriteIntent{}, err
	}
	return TrialWriteIntent{Operation: "branch", TrialWriteScope: draft.TrialWriteScope, Head: draft.Head, RequestSHA256: digest}, nil
}

func (t TrialPublisher) firstBranchPreflight(ctx context.Context, p *probe, e contracts.Enrollment, draft TrialWriteIntent, marker string, now func() time.Time) (Target, error) {
	target, _, err := t.originalPreflight(ctx, p, e, draft, marker, now)
	if err != nil {
		return Target{}, err
	}
	// Require a complete empty inventory. Even a prefix collision holds.
	// Git's empty lease independently protects the race after this read.
	if !unusedRepairBranch(ctx, p, t.root(), draft.Issue) || e.Validate(now().UTC()) != nil || t.Guard(ctx) != nil {
		return Target{}, hostedHold("unused repair branch unconfirmed")
	}
	return target, nil
}

func unusedRepairBranch(ctx context.Context, p *probe, root string, issue uint64) bool {
	var refs []stagedGitObject
	h, why := p.get(ctx, root+matchingTrialRefs(issue), &refs)
	return why == "" && len(h.Values("Link")) == 0 && refs != nil && len(refs) == 0 && ctx.Err() == nil
}

// CreateRepairBranch dispatches once from the restored private object store.
// Only ConfirmRepairBranch after App cleanup can establish the remote result.
func (t TrialPublisher) CreateRepairBranch(ctx context.Context, e contracts.Enrollment, draft TrialWriteIntent, marker, dir, format string) (AppScopeObservation, error) {
	var empty AppScopeObservation
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	intent, err := FirstBranchIntent(draft, marker)
	if err != nil || !ok || reader.service == nil || reader.root != t.root() || t.JWT == nil || t.Guard == nil || t.Reserve == nil ||
		!filepath.IsAbs(dir) || (format != "sha1" && format != "sha256") {
		return empty, hostedHold("first branch publisher unavailable")
	}
	if err := gitPushAvailable(); err != nil {
		return empty, err
	}
	p := &probe{origin: apiOrigin}
	target, err := t.firstBranchPreflight(ctx, p, e, draft, marker, time.Now)
	if err != nil {
		return empty, err
	}
	jwt, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return empty, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	started := false
	app, err := withAppScope(ctx, e, target, t.Installation, "push", jwt, client, apiOrigin, apiVersion, time.Now, t.Target.PublisherBotID,
		func(op context.Context, _ *appScopeHTTP, token string, expires time.Time) error {
			if _, err := t.firstBranchPreflight(op, p, e, draft, marker, time.Now); err != nil {
				return err
			}
			return t.reserveAndSendOriginal(op, intent, expires, func() error {
				if !time.Now().Before(target.Deadline) {
					return hostedHold("first branch enrollment expired")
				}
				result := pushFirstRepair(op, dir, intent.TrialWriteScope, intent.Head, format, token)
				started = result.ProcessStarted && (result.State == "new_ref_acknowledged" || result.State == "unconfirmed")
				if !started {
					return hostedHold("first branch creation not observed")
				}
				return nil
			})
		})
	if !started {
		app.State = "unconfirmed"
		if err == nil {
			err = hostedHold("first branch dispatch unconfirmed")
		}
	}
	return app, err
}

// ConfirmRepairBranch uses only the independent service reader. It verifies
// the file, parent, head, live issue, protection and absence of any prior PR.
func (t TrialPublisher) ConfirmRepairBranch(ctx context.Context, e contracts.Enrollment, draft TrialWriteIntent, marker string) error {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() {
		return hostedHold("independent branch reader unavailable")
	}
	_, _, err := t.repairDraftPreflight(ctx, &probe{origin: apiOrigin}, e, draft, marker, time.Now)
	return err
}
