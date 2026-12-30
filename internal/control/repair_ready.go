package control

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type readyReservation struct {
	Intent github.TrialWriteIntent `json:"intent"`
	CI     github.DraftCI          `json:"ci"`
	At     time.Time               `json:"reserved_at"`
}

type readyConfirmation struct {
	Dispatch string              `json:"dispatch_sha256"`
	Receipt  github.ReadyReceipt `json:"receipt"`
}

type readyOperations struct {
	now     func() time.Time
	guard   func(context.Context) error
	send    func(context.Context, func(github.TrialWriteIntent) error, func(context.Context) error) (github.AppScopeObservation, error)
	confirm func(context.Context, readyReservation) (github.ReadyReceipt, error)
}

// The PR may no longer be a draft. Inspect later records before any attempt
// to resume draft creation, including when an earlier record is missing.
func (j trialJournal) readyStarted() (bool, error) {
	return j.hasRepairRecord("intent-ready", "ready-dispatch", "ready-confirmed", "target", "acceptance")
}

func (j trialJournal) hasRepairRecord(keys ...string) (bool, error) {
	return j.hasReviewRecord(append(keys, "request-code-dispatch", "request-code-confirmed", "request-security-dispatch", "request-security-confirmed", "intent-request-code", "intent-request-security", "requests_checked")...)
}

func (j trialJournal) hasReviewRecord(keys ...string) (bool, error) {
	return j.hasPublicationRecord(append(keys, "review-ready", "signed", "decision")...)
}

func (j trialJournal) hasPublicationRecord(keys ...string) (bool, error) {
	for _, role := range repairCheckRoles {
		keys = append(keys, "dispatch-"+role, role+"-publication", role+"-receipt", role)
	}
	for _, key := range append(keys, "verified", "intent-merge", "merge-dispatch", "merge-reconciled", "merged") {
		if _, err := os.Lstat(j.path(key)); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// Derive the exact eligible pull from the original publication, and, if
// repaired, the verified handoff and the conditional push on that same PR.
func (j trialJournal) greenDraft(e contracts.Enrollment, p repairPublication, child *contracts.Admission, now time.Time) (github.DraftCI, error) {
	var empty github.DraftCI
	if e.Delivery == nil || !now.Before(e.ExpiresAt) {
		return empty, errRepairJournal
	}
	if _, err := j.originalEvidence(e, p.Draft, now); err != nil {
		return empty, err
	}
	current, err := j.repairRecords(p.Draft, e, now)
	if err != nil || current != p {
		return empty, errRepairJournal
	}
	pin, err := contracts.Digest(p)
	if err != nil {
		return empty, err
	}
	first, err := j.firstCI()
	if err != nil || first.Pull != p.Pull || first.PublicationSHA256 != pin || !contracts.IsDigest(first.ChecksSHA256) {
		return empty, errRepairJournal
	}
	if child == nil {
		if first.Failure != (contracts.DraftRepairFeedback{}) || j.confirmFirstCI(first, false) != nil {
			return empty, errRepairJournal
		}
		return first, nil
	}
	expected, err := p.restoredAdvance(*child)
	if err != nil || first.Failure != child.DraftRepair.Feedback {
		return empty, errRepairJournal
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	var a advanceReservation
	var dispatch repairDispatch
	var result advanceReceipt
	var corrected github.DraftCI
	for name, out := range map[string]any{"intent-advance": &a, "advance-dispatch": &dispatch, "advanced": &result, "corrected-ci": &corrected} {
		if readPrivatePlanAt(name+".json", out, 8192, root) != nil {
			return empty, errRepairJournal
		}
	}
	want := p.Pull
	want.Head = expected.Successor
	digest, err := contracts.Digest(dispatch)
	if err != nil || a.Plan != expected || a.At.Before(p.Admission.At) || !a.confirms(p, dispatch, e, now) || result.Dispatch != digest || result.Pull != want || want.Validate() != nil {
		return empty, errRepairJournal
	}
	pin, err = contracts.Digest(result)
	if err != nil || corrected.PublicationSHA256 != pin || corrected.Pull != want || !contracts.IsDigest(corrected.ChecksSHA256) || corrected.Failure != (contracts.DraftRepairFeedback{}) {
		return empty, errRepairJournal
	}
	return corrected, nil
}

func (r readyReservation) confirms(p repairPublication, d repairDispatch, e contracts.Enrollment, now time.Time) bool {
	pin, err := contracts.Digest(r)
	a := d.App
	return err == nil && pin == d.IntentSHA256 && a.Installation == p.Draft.Publisher && a.SchemaVersion == contracts.Version &&
		a.Effect == r.Intent.Operation && a.Permission == "pull_requests:write" && a.Target == p.advanceTarget(r.CI.Pull.Head, e) && a.State == "verified" && a.MintStatus == "issued" && a.RevocationStatus == "revoked" &&
		a.ExpiresAt != nil && !a.ObservedAt.Before(r.At) && !a.ObservedAt.After(now) && a.ObservedAt.Before(*a.ExpiresAt) && a.ObservedAt.Before(e.ExpiresAt)
}

func (j trialJournal) ensureReady(ctx context.Context, e contracts.Enrollment, p repairPublication, child *contracts.Admission, ci github.DraftCI, ops readyOperations) (github.ReadyReceipt, error) {
	var empty github.ReadyReceipt
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	read := func(name string, out any) error { return readPrivatePlanAt(name+".json", out, 8192, root) }
	var r readyReservation
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		current, err := j.greenDraft(e, p, child, ops.now().UTC())
		if err != nil || current != ci || ctx.Err() != nil {
			return errRepairJournal
		}
		if r.Intent.Operation != "" {
			var saved readyReservation
			if read("intent-ready", &saved) != nil || saved != r {
				return errRepairJournal
			}
		}
		return nil
	}
	if err := guard(ctx); err != nil {
		return empty, err
	}
	valid := func(i github.TrialWriteIntent) bool {
		return i.Operation == "ready" && i.TrialWriteScope == j.scope && i.Head == ci.Pull.Head && i.PullNumber == ci.Pull.PullNumber && contracts.IsDigest(i.RequestSHA256)
	}
	err = read("intent-ready", &r)
	if errors.Is(err, fs.ErrNotExist) {
		if started, err := j.readyStarted(); err != nil || started || ops.send == nil {
			return empty, errRepairJournal
		}
		owned := false
		reserve := func(i github.TrialWriteIntent) error {
			if owned || !valid(i) {
				return errRepairJournal
			}
			if err := guard(ctx); err != nil {
				return err
			}
			r = readyReservation{Intent: i, CI: ci, At: ops.now().UTC()}
			if !r.At.Before(e.ExpiresAt) || r.At.Before(p.Admission.At) {
				return errRepairJournal
			}
			if err := j.record("intent-ready", r); err != nil {
				return err
			}
			owned = true
			return guard(ctx)
		}
		app, sendErr := ops.send(ctx, reserve, guard)
		pin, err := contracts.Digest(r)
		dispatch := repairDispatch{IntentSHA256: pin, App: app}
		if !owned || err != nil || !r.confirms(p, dispatch, e, ops.now()) {
			return empty, errors.Join(errRepairJournal, sendErr)
		}
		if err := j.record("ready-dispatch", dispatch); err != nil {
			return empty, errors.Join(err, sendErr)
		}
		// A missing response is reconciled through the independent reader below.
	} else if err != nil || !valid(r.Intent) || r.CI != ci || r.At.Before(p.Admission.At) {
		return empty, errRepairJournal
	}
	snapshot := func() (string, error) {
		if err := guard(ctx); err != nil {
			return "", err
		}
		var d repairDispatch
		if read("ready-dispatch", &d) != nil || !r.confirms(p, d, e, ops.now()) {
			return "", errRepairJournal
		}
		return contracts.Digest(d)
	}
	before, err := snapshot()
	if err != nil {
		return empty, err
	}
	result, err := ops.confirm(ctx, r)
	if err != nil {
		return empty, err
	}
	after, err := snapshot()
	if err != nil || before != after || result.Intent != r.Intent || result.Event == 0 || result.At.Before(r.At.Truncate(time.Second)) || result.At.After(ops.now()) {
		return empty, errRepairJournal
	}
	// Request IDs can appear later. Keep the transition receipt immutable.
	transition := result
	transition.CodeRequest, transition.SecurityRequest = 0, 0
	confirmation := readyConfirmation{Dispatch: before, Receipt: transition}
	var saved readyConfirmation
	if err := read("ready-confirmed", &saved); errors.Is(err, fs.ErrNotExist) {
		if err := j.record("ready-confirmed", confirmation); err != nil {
			return empty, err
		}
	} else if err != nil || saved != confirmation {
		return empty, errRepairJournal
	}
	return result, nil
}
