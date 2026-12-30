package control

import (
	"context"
	"errors"
	"io/fs"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type acceptanceOps struct {
	guard   func(context.Context) error
	observe func(context.Context, string, *providerconfig.SignedAcceptance) error
	verify  func(providerconfig.SignedAcceptance) error
}

// The observer is read-only. A lost reply can be evaluated again for the
// same target. Never recreate missing evidence downstream of a review write.
func (j trialJournal) ensureRepairAcceptance(ctx context.Context, req providerconfig.AcceptanceRequest, ready github.ReadyReceipt, ops acceptanceOps) error {
	i := ready.Intent
	if ops.guard == nil || ops.verify == nil || ops.observe == nil || ready.Event == 0 || ready.At.IsZero() || i.Operation != "ready" || i.TrialWriteScope != j.scope || i.Head != req.Pull.Head || i.PullNumber != req.Pull.PullNumber || req.Pull.Base != j.scope.Base || req.Pull.Validate() != nil || req.Criteria != j.scope.Criteria || req.Issue != j.scope.Issue || !contracts.IsDigest(req.Revision) {
		return errRepairJournal
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	requests := ready.CodeRequest != 0 || ready.SecurityRequest != 0
	ready.CodeRequest, ready.SecurityRequest = 0, 0
	read := func(name string, out any) error { return readPrivatePlanAt(name+".json", out, 8192, root) }
	guard := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		var saved readyConfirmation
		var reservation readyReservation
		var dispatch repairDispatch
		if read("ready-confirmed", &saved) != nil || saved.Receipt != ready || read("intent-ready", &reservation) != nil || reservation.Intent != i || reservation.CI.Pull != req.Pull || read("ready-dispatch", &dispatch) != nil {
			return errRepairJournal
		}
		pin, err := contracts.Digest(reservation)
		if err != nil || dispatch.IntentSHA256 != pin {
			return errRepairJournal
		}
		d, err := contracts.Digest(dispatch)
		if err != nil || saved.Dispatch != d {
			return errRepairJournal
		}
		return ctx.Err()
	}
	if err := guard(); err != nil {
		return err
	}
	var target providerconfig.AcceptanceRequest
	if err := read("target", &target); errors.Is(err, fs.ErrNotExist) {
		if started, err := j.hasRepairRecord("acceptance"); err != nil || started || requests {
			return errRepairJournal
		}
		if err := j.record("target", req); err != nil {
			return err
		}
	} else if err != nil || target != req {
		return errRepairJournal
	}
	check := func() error {
		if err := guard(); err != nil {
			return err
		}
		var saved providerconfig.AcceptanceRequest
		if read("target", &saved) != nil || saved != req {
			return errRepairJournal
		}
		return nil
	}
	verify := func(a providerconfig.SignedAcceptance) error {
		if err := check(); err != nil {
			return err
		}
		o := a.Observation
		if o.Revision != req.Revision || o.Pull != req.Pull || o.Criteria != req.Criteria || o.Issue != req.Issue || o.Repository != j.scope.Repository {
			return errRepairJournal
		}
		return ops.verify(a)
	}
	var a providerconfig.SignedAcceptance
	if err := read("acceptance", &a); errors.Is(err, fs.ErrNotExist) {
		if started, err := j.hasRepairRecord(); err != nil || started || requests {
			return errRepairJournal
		}
		if err := check(); err != nil {
			return err
		}
		if err := ops.observe(ctx, j.path("target"), &a); err != nil {
			return err
		}
		if err := verify(a); err != nil {
			return err
		}
		if err := j.record("acceptance", a); err != nil {
			return err
		}
	} else if err != nil {
		return errRepairJournal
	}
	var saved providerconfig.SignedAcceptance
	if read("acceptance", &saved) != nil {
		return errRepairJournal
	}
	return verify(saved)
}
