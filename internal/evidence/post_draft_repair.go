package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type draftRepairRecord struct {
	SchemaVersion int                   `json:"schema_version"`
	Scope         contracts.Scope       `json:"scope"`
	EpochID       string                `json:"epoch_id"`
	OwnerUID      uint32                `json:"owner_uid"`
	Repair        contracts.DraftRepair `json:"repair"`
}

// RecordDraftRepair retains one exact correction per original run before the
// admission update. Return the first permitted record on a logical retry so a
// crashed client resubmits identical bytes, including its original deadline.
func (s Store) RecordDraftRepair(ctx context.Context, a contracts.Admission, uid uint32, repair contracts.DraftRepair) (contracts.DraftRepair, error) {
	var empty contracts.DraftRepair
	if repair.Service != (contracts.DraftRepairServiceDecision{}) || repair.OwnerUID != uid {
		return empty, contracts.Reject(contracts.CodeConflict, "draft repair differs from the authenticated owner")
	}
	return s.recordRepair(ctx, a, repair)
}

// RecordServiceDraftRepair shares the owner's durable reservation. The caller
// must recheck mutable policy and live evidence before each external effect.
func (s Store) RecordServiceDraftRepair(ctx context.Context, e contracts.Enrollment, m contracts.Manifest, a contracts.Admission, repair contracts.DraftRepair) (contracts.DraftRepair, error) {
	if repair.Service == (contracts.DraftRepairServiceDecision{}) || a.Scope != e.Scope || a.EpochID != e.EpochID {
		return contracts.DraftRepair{}, contracts.Reject(contracts.CodeConflict, "expected an enrolled service repair")
	}
	if err := repair.ValidateInput(e, m, a.RequestDigest); err != nil {
		return contracts.DraftRepair{}, err
	}
	return s.recordRepair(ctx, a, repair)
}

// ResumeServiceDraftRepair returns the original signed bytes for a pending
// update. The caller must freshly observe the same failure. Missing or invalid
// evidence is a hold, never permission to sign again or extend the deadline.
func (s Store) ResumeServiceDraftRepair(ctx context.Context, e contracts.Enrollment, m contracts.Manifest, a contracts.Admission, fresh contracts.DraftRepair, now time.Time) (contracts.DraftRepair, error) {
	var empty contracts.DraftRepair
	if a.Scope != e.Scope || a.EpochID != e.EpochID || fresh.Service.Signature != "" || fresh.Service.Principal == "" || fresh.OwnerUID != 0 ||
		fresh.AuthorizedAt.After(now) || !now.Before(fresh.Deadline) {
		return empty, contracts.Reject(contracts.CodeConflict, "expected a current unsigned service observation")
	}
	if err := m.Validate(e, now.UTC()); err != nil {
		return empty, err
	}
	prior, err := s.readDraftRepair(ctx, a.Scope, a.EpochID, a.Run, true)
	if err != nil {
		return empty, err
	}
	signed := prior.Repair
	if signed.Service.Signature == "" || signed.AuthorizedAt.After(fresh.AuthorizedAt) || !now.Before(signed.Deadline) {
		return empty, contracts.Reject(contracts.CodeConflict, "no current service authorization for the retained repair")
	}
	if err := signed.ValidateInput(e, m, a.RequestDigest); err != nil {
		return empty, err
	}
	if err := signed.CheckOriginal(a); err != nil {
		return empty, err
	}
	// Compare every non-window field after verifying the original signature.
	fresh.Service.Signature = signed.Service.Signature
	if !signed.SameDecision(fresh) {
		return empty, contracts.Reject(contracts.CodeConflict, "repair observation changed after reservation")
	}
	return signed, nil
}

func (s Store) recordRepair(ctx context.Context, a contracts.Admission, repair contracts.DraftRepair) (contracts.DraftRepair, error) {
	var empty contracts.DraftRepair
	uid := repair.OwnerUID
	if err := repair.Validate(); err != nil {
		return empty, err
	}
	if err := repair.CheckOriginal(a); err != nil {
		return empty, err
	}
	scope, name, err := draftRepairPath(a.Scope, a.EpochID, a.Run)
	if err != nil {
		return empty, err
	}
	record := draftRepairRecord{contracts.Version, a.Scope, a.EpochID, uid, repair}
	data, err := json.Marshal(record)
	if err != nil {
		return empty, err
	}
	err = s.publish(ctx, scope, name, append(data, '\n'), jsoninput.MaxBytes)
	if err == nil {
		return repair, nil
	}
	var conflict *contracts.Error
	if !errors.As(err, &conflict) || conflict.Code != contracts.CodeConflict {
		return empty, err
	}
	prior, err := s.readDraftRepair(ctx, a.Scope, a.EpochID, a.Run, true)
	if err != nil {
		return empty, err
	}
	if prior.OwnerUID != uid || !prior.Repair.SameDecision(repair) {
		return empty, contracts.Reject(contracts.CodeConflict, "another correction is already retained for the original delivery")
	}
	return prior.Repair, nil
}

// VerifyDraftRepair checks the decision retained for a restored repair.
func (s Store) VerifyDraftRepair(ctx context.Context, a contracts.Admission, repair contracts.DraftRepair) error {
	if a.DraftRepair == nil || a.RequestDigest != repair.OriginalRequestSHA256 ||
		a.Run.WorkflowID != contracts.DraftRepairWorkflowID(repair.OriginalRun) || *a.DraftRepair != repair {
		return contracts.Reject(contracts.CodeConflict, "retained correction differs from the repair child")
	}
	record, err := s.readDraftRepair(ctx, a.Scope, a.EpochID, repair.OriginalRun, false)
	if err != nil {
		return err
	}
	if record.Repair != repair {
		return contracts.Reject(contracts.CodeEvidenceLost, "retained correction differs from the repair child")
	}
	return nil
}

func (s Store) readDraftRepair(ctx context.Context, scope contracts.Scope, epoch string, original contracts.RunRef, syncPublication bool) (draftRepairRecord, error) {
	var record draftRepairRecord
	if err := ctx.Err(); err != nil {
		return record, err
	}
	scopeDir, name, err := draftRepairPath(scope, epoch, original)
	if err != nil {
		return record, err
	}
	dir, err := s.openRunDir(scopeDir, name, false)
	if err != nil {
		return record, contracts.WithCause(contracts.CodeEvidenceLost, "open retained correction", err)
	}
	defer dir.Close()
	raw, err := readFile(dir, jsoninput.MaxBytes)
	if err != nil || jsoninput.Decode(raw, &record) != nil || record.SchemaVersion != contracts.Version ||
		record.Scope != scope || record.EpochID != epoch || record.OwnerUID != record.Repair.OwnerUID ||
		record.Repair.OriginalRun != original || record.Repair.Validate() != nil {
		return draftRepairRecord{}, contracts.WithCause(contracts.CodeEvidenceLost, "retained correction differs from the repair child", err)
	}
	if syncPublication {
		// A concurrent winner may have linked its record before syncing the
		// directory. Reconcile only after that link is durable.
		if err := syncDir(dir); err != nil {
			return draftRepairRecord{}, contracts.WithCause(contracts.CodeEvidenceLost, "persist retained correction", err)
		}
	}
	return record, ctx.Err()
}

func draftRepairPath(scope contracts.Scope, epoch string, original contracts.RunRef) (string, string, error) {
	dir, run, err := artifactDirs(scope, epoch, original)
	return dir, "draft-repair-" + run, err
}
