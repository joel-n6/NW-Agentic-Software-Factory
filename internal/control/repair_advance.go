package control

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Construct only from the restored successor handoff and the original
// publication covered by the signed service decision. No key or token is
// written to the journal.
type repairAdvancePlan struct {
	Publication string           `json:"publication_sha256"`
	Decision    string           `json:"decision_sha256"`
	Run         contracts.RunRef `json:"successor_run"`
	Handoff     string           `json:"successor_handoff_sha256"`
	Successor   string           `json:"successor"`
}

type advanceReservation struct {
	Plan repairAdvancePlan `json:"plan"`
	At   time.Time         `json:"reserved_at"`
}

type advanceReceipt struct {
	Dispatch string                       `json:"dispatch_sha256"`
	Pull     contracts.ReviewPullIdentity `json:"pull"`
}

func (p repairPublication) advanceTarget(next string, e contracts.Enrollment) github.Target {
	i := p.Draft.Intent
	return github.Target{SchemaVersion: contracts.Version, Scope: p.Pull.Scope, EnrollmentSHA256: p.Draft.Enrollment,
		Owner: i.Repository.Owner, Repository: i.Repository.Name, RepositoryID: i.Repository.ID, HeadRepositoryID: i.Repository.ID,
		BaseBranch: github.TrialBase, BaseSHA: p.Pull.Base, HeadBranch: i.Branch, HeadSHA: next,
		DraftID: p.Pull.PullID, DraftNumber: p.Pull.PullNumber, CheckName: e.Delivery.RepairGrant.Check.Name, CheckAppID: e.Delivery.RepairGrant.Check.AppID, Deadline: e.ExpiresAt}
}

func (r advanceReservation) confirms(p repairPublication, dispatch repairDispatch, e contracts.Enrollment, at time.Time) bool {
	pin, err := contracts.Digest(r)
	a := dispatch.App
	return err == nil && dispatch.IntentSHA256 == pin && a.SchemaVersion == contracts.Version &&
		a.Installation == p.Draft.Publisher && a.Target == p.advanceTarget(r.Plan.Successor, e) &&
		a.Effect == "push" && a.Permission == "contents:write" && a.MintStatus == "issued" &&
		a.State == "verified" && a.RevocationStatus == "revoked" && a.ExpiresAt != nil &&
		!a.ObservedAt.Before(r.At) && !a.ObservedAt.After(at) && a.ObservedAt.Before(*a.ExpiresAt) && a.ObservedAt.Before(e.ExpiresAt)
}

type advanceOperations struct {
	now     func() time.Time
	guard   func(context.Context) error
	push    func(context.Context, github.Target) (github.AppScopeObservation, error)
	confirm func(context.Context, github.RepairAdvance) (contracts.ReviewPullIdentity, error)
}

// advanceRepair reserves before any possible Git write. A restart can only
// read back a reserved operation, even if a prior process died inside push.
// Without a verified cleanup record the hold requires operator reconciliation.
func (j trialJournal) advanceRepair(ctx context.Context, e contracts.Enrollment, p repairPublication, plan repairAdvancePlan, ops advanceOperations) error {
	pub, err := contracts.Digest(p)
	expected := p.Pull
	expected.Head = plan.Successor
	if e.Delivery == nil || e.Delivery.RepairGrant.Check.Name == "" || e.Delivery.RepairGrant.Check.AppID == 0 ||
		err != nil || pub != plan.Publication || !contracts.IsDigest(plan.Decision) || !contracts.IsDigest(plan.Handoff) ||
		plan.Handoff == p.Draft.Handoff || plan.Run.WorkflowID != contracts.DraftRepairWorkflowID(p.Draft.Run) || plan.Run.RunID == "" || plan.Run.RunID == p.Draft.Run.RunID ||
		expected.Validate() != nil || expected.Head == p.Pull.Head || strings.Trim(expected.Head, "0") == "" || len(expected.Head) != len(p.Pull.Head) ||
		ops.now == nil || ops.guard == nil || ops.confirm == nil {
		return errRepairJournal
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return errRepairJournal
	}
	defer root.Close()
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := ops.now().UTC()
		if !at.Before(e.ExpiresAt) {
			return errRepairJournal
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		at = ops.now().UTC()
		original, err := j.repairRecords(p.Draft, e, at)
		if err != nil || original != p || !at.Before(e.ExpiresAt) || ctx.Err() != nil {
			return errRepairJournal
		}
		return nil
	}
	if err := current(); err != nil {
		return err
	}
	var reservation advanceReservation
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 8192, root) }
	err = read("intent-advance", &reservation)
	if errors.Is(err, fs.ErrNotExist) {
		// A later record without its reservation is inconsistent, not a new slot.
		var dispatch repairDispatch
		var receipt advanceReceipt
		var outcome github.DraftCI
		if ops.push == nil || !errors.Is(read("corrected-ci", &outcome), fs.ErrNotExist) || !errors.Is(read("advance-dispatch", &dispatch), fs.ErrNotExist) || !errors.Is(read("advanced", &receipt), fs.ErrNotExist) {
			return errRepairJournal
		}
		reservation = advanceReservation{Plan: plan, At: ops.now().UTC()}
		if err := j.record("intent-advance", reservation); err != nil {
			return errors.Join(errRepairJournal, err)
		}
		if err := current(); err != nil {
			return err
		}
		var saved advanceReservation
		if read("intent-advance", &saved) != nil || saved != reservation || !reservation.At.Before(e.ExpiresAt) || reservation.At.Before(p.Admission.At) || reservation.At.After(ops.now()) {
			return errRepairJournal
		}
		pin, err := contracts.Digest(reservation)
		if err != nil {
			return errRepairJournal
		}
		app, pushErr := ops.push(ctx, p.advanceTarget(plan.Successor, e))
		dispatch = repairDispatch{IntentSHA256: pin, App: app}
		if !reservation.confirms(p, dispatch, e, ops.now()) || j.record("advance-dispatch", dispatch) != nil {
			return errors.Join(errRepairJournal, pushErr)
		}
		if pushErr != nil {
			return pushErr
		}
	} else if err != nil || reservation.Plan != plan {
		return errRepairJournal
	}

	snapshot := func() (string, error) {
		if err := current(); err != nil {
			return "", err
		}
		var saved advanceReservation
		var dispatch repairDispatch
		if read("intent-advance", &saved) != nil || saved != reservation || saved.At.Before(p.Admission.At) ||
			read("advance-dispatch", &dispatch) != nil || !saved.confirms(p, dispatch, e, ops.now()) {
			return "", errRepairJournal
		}
		return contracts.Digest(dispatch)
	}
	before, err := snapshot()
	if err != nil {
		return err
	}
	id, err := ops.confirm(ctx, github.RepairAdvance{Original: p.Pull, Successor: plan.Successor})
	if err != nil {
		return err
	}
	after, err := snapshot()
	if err != nil {
		return err
	}
	if before != after || id != expected {
		return errRepairJournal
	}
	receipt := advanceReceipt{Dispatch: before, Pull: id}
	var saved advanceReceipt
	if err := read("advanced", &saved); errors.Is(err, fs.ErrNotExist) {
		return j.record("advanced", receipt)
	} else if err != nil || saved != receipt {
		return errRepairJournal
	}
	return nil
}
