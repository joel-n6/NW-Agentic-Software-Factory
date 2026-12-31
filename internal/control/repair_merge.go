package control

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type mergeReservation struct {
	Intent github.TrialWriteIntent `json:"intent"`
	Plan   github.RepairMergePlan  `json:"plan"`
	At     time.Time               `json:"at"`
}
type mergeDispatch struct {
	Reservation string                     `json:"reservation_sha256"`
	App         github.AppScopeObservation `json:"publisher"`
	Reply       github.MergeAcknowledgment `json:"reply"`
}
type repairMergeOps struct {
	now    func() time.Time
	guard  func(context.Context) error
	submit func(context.Context, func(github.TrialWriteIntent) error) (github.MergeAcknowledgment, github.AppScopeObservation, error)
	read   func(context.Context, github.MergeAcknowledgment, time.Time, time.Time) (github.TrialMergeResult, error)
}

func (r mergeReservation) confirmsMerge(d mergeDispatch, p repairPublication, e contracts.Enrollment, now time.Time) bool {
	pin, err := contracts.Digest(r)
	app := d.App
	return err == nil && d.Reservation == pin && d.Reply.Lost == (d.Reply.Revision == "") &&
		app.SchemaVersion == contracts.Version && app.Target == p.advanceTarget(r.Intent.Head, e) && app.Installation == p.Draft.Publisher &&
		app.Effect == "merge" && app.Permission == "contents:write" && app.State == "verified" && app.MintStatus == "issued" && app.RevocationStatus == "revoked" &&
		app.ExpiresAt != nil && !app.ObservedAt.Before(r.At) && !app.ObservedAt.After(now) && app.ObservedAt.Before(*app.ExpiresAt) && app.ObservedAt.Before(e.ExpiresAt)
}

// Only the process that creates intent-merge may dispatch. A restart needs
// durable cleanup evidence, and can only read the exact merged PR and tree.
func (j trialJournal) ensureRepairMerge(ctx context.Context, e contracts.Enrollment, p repairPublication, plan github.RepairMergePlan, ops repairMergeOps) (string, error) {
	if ops.guard == nil || ops.read == nil || ops.now == nil || e.Delivery == nil || !contracts.IsDigest(plan.Decision) || p.Draft.Intent.TrialWriteScope != j.scope {
		return "", errRepairJournal
	}
	pull := plan.Window.CI.Pull
	want, err := github.RepairMergeIntent(j.scope, pull)
	if err != nil || pull.Scope != e.Scope || pull.PullID != p.Pull.PullID || pull.PullNumber != p.Pull.PullNumber || plan.Observed.Pull != pull || plan.Window.First != p.Pull.Head {
		return "", errRepairJournal
	}
	pin, err := contracts.Digest(plan)
	if err != nil {
		return "", err
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 16384, root) }
	guard := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		for _, key := range []string{"decision", "code", "security", "policy", "verified"} {
			var digest string
			if read(key, &digest) != nil || digest != plan.Decision {
				return errRepairJournal
			}
		}
		return ctx.Err()
	}
	if err := guard(); err != nil {
		return "", err
	}
	var r mergeReservation
	if err := read("intent-merge", &r); errors.Is(err, fs.ErrNotExist) {
		if ops.submit == nil || j.noMergeStarted() != nil || !ops.now().Before(e.ExpiresAt) {
			return "", errRepairJournal
		}
		owned := false
		reserve := func(i github.TrialWriteIntent) error {
			if owned || i != want || j.noMergeStarted() != nil {
				return errRepairJournal
			}
			if err := guard(); err != nil {
				return err
			}
			r = mergeReservation{Intent: i, Plan: plan, At: ops.now().UTC()}
			if !r.At.Before(e.ExpiresAt) || r.At.Before(plan.Window.Ready.At) {
				return errRepairJournal
			}
			if err := j.record("intent-merge", r); err != nil {
				return err
			}
			owned = true
			return nil
		}
		reply, app, err := ops.submit(ctx, reserve)
		if err != nil {
			return "", err
		}
		var saved mergeReservation
		if !owned || read("intent-merge", &saved) != nil || !saved.matches(r.Intent, pin, r.At) {
			return "", errRepairJournal
		}
		digest, err := contracts.Digest(r)
		d := mergeDispatch{digest, app, reply}
		if err != nil || !r.confirmsMerge(d, p, e, ops.now()) {
			return "", errRepairJournal
		}
		if err := j.record("merge-dispatch", d); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	if !r.matches(want, pin, r.At) || r.At.Before(plan.Window.Ready.At) || r.At.Before(p.Admission.At) {
		return "", errRepairJournal
	}
	snapshot := func() (mergeDispatch, error) {
		var saved mergeReservation
		var d mergeDispatch
		if err := guard(); err != nil {
			return d, err
		}
		if read("intent-merge", &saved) != nil || !saved.matches(r.Intent, pin, r.At) || read("merge-dispatch", &d) != nil || !r.confirmsMerge(d, p, e, ops.now()) {
			return d, errRepairJournal
		}
		return d, nil
	}
	d, err := snapshot()
	if err != nil {
		return "", err
	}
	result, err := ops.read(ctx, d.Reply, r.At, d.App.ObservedAt)
	if err != nil {
		return "", err
	}
	after, err := snapshot()
	if err != nil {
		return "", err
	}
	first, aErr := contracts.Digest(d)
	second, bErr := contracts.Digest(after)
	merged := pull
	merged.Head = result.Revision
	if aErr != nil || bErr != nil || first != second || merged.Validate() != nil || len(merged.Head) != len(pull.Head) || merged.Head == pull.Head || result.Reconciled != d.Reply.Lost || !result.Reconciled && result.Revision != d.Reply.Revision {
		return "", errRepairJournal
	}
	var prior, confirmed string
	prev := read("merge-reconciled", &prior)
	done := read("merged", &confirmed)
	if result.Reconciled && errors.Is(prev, fs.ErrNotExist) && errors.Is(done, fs.ErrNotExist) {
		if err := j.record("merge-reconciled", result.Revision); err != nil {
			return "", err
		}
	} else if result.Reconciled && (prev != nil || prior != result.Revision) || !result.Reconciled && !errors.Is(prev, fs.ErrNotExist) {
		return "", errRepairJournal
	}
	if errors.Is(done, fs.ErrNotExist) {
		if err := j.record("merged", result.Revision); err != nil {
			return "", err
		}
	} else if done != nil || confirmed != result.Revision {
		return "", errRepairJournal
	}
	return result.Revision, nil
}

func (r mergeReservation) matches(intent github.TrialWriteIntent, pin string, at time.Time) bool {
	got, err := contracts.Digest(r.Plan)
	return err == nil && got == pin && r.Intent == intent && r.At == at
}

// After the PR closes, its open-review inventory can no longer be queried.
// Load the exact original plan, never a replacement plan for the same issue.
func (j trialJournal) reservedRepairMerge() (github.RepairMergePlan, error) {
	var r mergeReservation
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return github.RepairMergePlan{}, err
	}
	defer root.Close()
	if readPrivatePlanAt("intent-merge.json", &r, 16384, root) != nil || r.Intent.TrialWriteScope != j.scope || r.Intent.Operation != "merge" {
		return github.RepairMergePlan{}, errRepairJournal
	}
	return r.Plan, nil
}
