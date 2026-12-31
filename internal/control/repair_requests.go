package control

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type requestOperations struct {
	now     func() time.Time
	poll    time.Duration
	guard   func(context.Context) error
	inspect func(context.Context) (github.RepairRequestStatus, error)
	send    func(context.Context, github.RepairRequestStatus, func(github.TrialWriteIntent) error, func(context.Context) error) (github.AppScopeObservation, error)
}

type requestConfirmation struct {
	Dispatch string    `json:"dispatch_sha256"`
	ID       uint64    `json:"id,string"`
	At       time.Time `json:"at"`
}

// Require a complete dispatch, including cleanup, and an independently
// observed comment. Never retry a consumed intent, even if GitHub is silent.
func (j trialJournal) reconcileRequests(s github.RepairRequestStatus, e contracts.Enrollment, p repairPublication, ci github.DraftCI, now time.Time, recoverMissing bool) error {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 8192, root) }
	for _, role := range []struct {
		op string
		id uint64
		at time.Time
	}{
		{"request-code", s.Ready.CodeRequest, s.CodeAt}, {"request-security", s.Ready.SecurityRequest, s.SecurityAt},
	} {
		var r readyReservation
		var d repairDispatch
		var saved requestConfirmation
		res := read("intent-"+role.op, &r)
		sent := read(role.op+"-dispatch", &d)
		found := read(role.op+"-confirmed", &saved)
		if errors.Is(res, fs.ErrNotExist) && errors.Is(sent, fs.ErrNotExist) && errors.Is(found, fs.ErrNotExist) && role.id == 0 && role.at.IsZero() {
			continue
		}
		intent, err := github.RepairRequestIntent(s.Ready.Intent, role.op)
		if err != nil || res != nil || sent != nil || r.CI != ci || r.Intent != intent || r.At.Before(s.Ready.At) || role.id == 0 || role.at.Before(r.At.Truncate(time.Second)) || role.at.After(now) || !role.at.Before(e.ExpiresAt) || !r.confirms(p, d, e, now) {
			return errRepairJournal
		}
		pin, err := contracts.Digest(d)
		if err != nil {
			return err
		}
		confirmation := requestConfirmation{pin, role.id, role.at}
		if recoverMissing && errors.Is(found, fs.ErrNotExist) {
			if err := j.record(role.op+"-confirmed", confirmation); err != nil {
				return err
			}
		} else if found != nil || saved != confirmation {
			return errRepairJournal
		}
	}
	return nil
}

func (j trialJournal) ensureRepairRequests(ctx context.Context, e contracts.Enrollment, p repairPublication, w github.RepairReviewWindow, ops requestOperations) (github.ReadyReceipt, error) {
	var empty github.ReadyReceipt
	if ops.now == nil || ops.guard == nil || ops.inspect == nil || ops.send == nil || e.Delivery == nil || w.Ready.Intent.TrialWriteScope != j.scope || w.Ready.Intent.Head != w.CI.Pull.Head || w.Ready.Intent.PullNumber != w.CI.Pull.PullNumber || w.Ready.Event == 0 {
		return empty, errRepairJournal
	}
	ctx, cancel := context.WithDeadline(ctx, e.ExpiresAt)
	defer cancel()
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		if !ops.now().Before(e.ExpiresAt) {
			return errRepairJournal
		}
		return ctx.Err()
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	var prior github.RepairRequestStatus
	for {
		if err := guard(ctx); err != nil {
			return empty, err
		}
		status, err := ops.inspect(ctx)
		if err != nil {
			return empty, err
		}
		if err := guard(ctx); err != nil {
			return empty, err
		}
		if status.Ready.Intent != w.Ready.Intent || status.Ready.Event != w.Ready.Event || !status.Ready.At.Equal(w.Ready.At) {
			return empty, errRepairJournal
		}
		var saved github.ReadyReceipt
		err = readPrivatePlanAt("requests_checked.json", &saved, 8192, root)
		if err == nil {
			if !status.Done || status.Next != (github.TrialWriteIntent{}) || saved != status.Ready || j.reconcileRequests(status, e, p, w.CI, ops.now(), false) != nil {
				return empty, errRepairJournal
			}
			return saved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return empty, errRepairJournal
		}
		if later, err := j.hasReviewRecord(); err != nil || later {
			return empty, errRepairJournal
		}
		if err := j.reconcileRequests(status, e, p, w.CI, ops.now(), true); err != nil {
			return empty, err
		}
		if status.Done {
			if status.Next != (github.TrialWriteIntent{}) {
				return empty, errRepairJournal
			}
			if err := j.record("requests_checked", status.Ready); err != nil {
				return empty, err
			}
			return status.Ready, nil
		}
		if status.Next.Operation != "" && status == prior {
			intent, err := github.RepairRequestIntent(w.Ready.Intent, status.Next.Operation)
			if err != nil || intent != status.Next {
				return empty, errRepairJournal
			}
			var reserved readyReservation
			reserve := func(i github.TrialWriteIntent) error {
				if i != intent || reserved.Intent.Operation != "" {
					return errRepairJournal
				}
				if err := guard(ctx); err != nil {
					return err
				}
				if err := j.reconcileRequests(status, e, p, w.CI, ops.now(), true); err != nil {
					return err
				}
				if later, err := j.hasReviewRecord("requests_checked"); err != nil || later {
					return errRepairJournal
				}
				r := readyReservation{Intent: i, CI: w.CI, At: ops.now().UTC()}
				if err := j.record("intent-"+i.Operation, r); err != nil {
					return err
				}
				reserved = r
				return nil
			}
			app, sendErr := ops.send(ctx, status, reserve, guard)
			if reserved.Intent.Operation == "" {
				if github.RepairRequestChanged(sendErr) && (app.RevocationStatus == "revoked" || app.MintStatus == "" && app.RevocationStatus == "") {
					prior = github.RepairRequestStatus{}
					continue
				}
				return empty, errors.Join(errRepairJournal, sendErr)
			}
			pin, err := contracts.Digest(reserved)
			d := repairDispatch{IntentSHA256: pin, App: app}
			if err != nil || !reserved.confirms(p, d, e, ops.now()) {
				return empty, errors.Join(errRepairJournal, sendErr)
			}
			if err := j.record(intent.Operation+"-dispatch", d); err != nil {
				return empty, err
			}
			// A successful HTTP response and a lost response both require readback.
			prior = github.RepairRequestStatus{}
			continue
		}
		prior = status
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-time.After(ops.poll):
		}
	}
}

// After requests_checked the strict draft inventory can legitimately contain
// review service checks. Resume with the independent accepted-review reader.
// Never infer that a missing earlier receipt permits another request.
func (j trialJournal) completedRequests(e contracts.Enrollment, p repairPublication, ci github.DraftCI, now time.Time) (github.ReadyReceipt, bool, error) {
	if err := j.noMergeStarted(); err != nil {
		return github.ReadyReceipt{}, false, err
	}
	return j.readCompletedRequests(e, p, ci, now)
}
func (j trialJournal) readCompletedRequests(e contracts.Enrollment, p repairPublication, ci github.DraftCI, now time.Time) (github.ReadyReceipt, bool, error) {
	var empty github.ReadyReceipt
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, false, err
	}
	defer root.Close()
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 8192, root) }
	var ready github.ReadyReceipt
	if err := read("requests_checked", &ready); errors.Is(err, fs.ErrNotExist) {
		if later, err := j.hasReviewRecord(); err != nil || later {
			return empty, false, errRepairJournal
		}
		return empty, false, nil
	} else if err != nil {
		return empty, false, err
	}
	var r readyReservation
	var d repairDispatch
	var saved readyConfirmation
	i := ready.Intent
	if !now.Before(e.ExpiresAt) || i.Operation != "ready" || i.TrialWriteScope != j.scope || i.Head != ci.Pull.Head || i.PullNumber != ci.Pull.PullNumber || !contracts.IsDigest(i.RequestSHA256) || ready.Event == 0 {
		return empty, false, errRepairJournal
	}
	if read("intent-ready", &r) != nil || r.CI != ci || r.Intent != i || r.At.Before(p.Admission.At) || ready.At.Before(r.At.Truncate(time.Second)) || ready.At.After(now) {
		return empty, false, errRepairJournal
	}
	if read("ready-dispatch", &d) != nil || !r.confirms(p, d, e, now) {
		return empty, false, errRepairJournal
	}
	pin, err := contracts.Digest(d)
	transition := ready
	transition.CodeRequest, transition.SecurityRequest = 0, 0
	if err != nil || read("ready-confirmed", &saved) != nil || saved.Dispatch != pin || saved.Receipt != transition {
		return empty, false, errRepairJournal
	}
	return ready, true, nil
}

func (j trialJournal) verifyReviewRequests(e contracts.Enrollment, p repairPublication, ci github.DraftCI, ready github.ReadyReceipt, live github.RepairReviewState, now time.Time) error {
	if live.First != p.Pull.Head || live.Pull != ci.Pull || live.CI != ci.ChecksSHA256 || live.Ready.Intent != (github.TrialWriteIntent{}) {
		return errRepairJournal
	}
	observed := live.Ready
	observed.Intent = ready.Intent
	if observed != ready {
		return errRepairJournal
	}
	return j.reconcileRequests(github.RepairRequestStatus{Ready: observed, CodeAt: live.CodeAt, SecurityAt: live.SecurityAt, Done: true}, e, p, ci, now, false)
}
