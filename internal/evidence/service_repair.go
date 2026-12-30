package evidence

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RequestServiceDraftRepair consumes a signing opportunity before contacting
// the independent service. The ordinary owner/service reservation still
// arbitrates admission. Losing a signing reply cannot mint another window.
func (s Store) RequestServiceDraftRepair(ctx context.Context, e contracts.Enrollment, m contracts.Manifest, a contracts.Admission, pull contracts.ReviewPullIdentity, fresh contracts.DraftRepair, clock func() time.Time, request func(context.Context, contracts.DraftRepair) (string, error)) (contracts.DraftRepair, error) {
	var empty contracts.DraftRepair
	if s.Root != e.EvidenceRoot {
		return empty, contracts.Reject(contracts.CodeConflict, "repair reservation requires the enrolled evidence root")
	}
	if clock == nil || request == nil || ctx.Err() != nil {
		return empty, contracts.Reject(contracts.CodeInvalid, "missing repair decision service")
	}
	expected, err := contracts.PrepareServiceRepair(e, m, a, pull, fresh.Feedback.PublicationSHA256, fresh.Feedback, fresh.Correction, fresh.AuthorizedAt)
	if err != nil || expected != fresh {
		return empty, contracts.Reject(contracts.CodeConflict, "repair request differs from the first handoff")
	}
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := clock().UTC()
		if fresh.AuthorizedAt.After(now) || !now.Before(fresh.Deadline) {
			return contracts.Reject(contracts.CodeExpired, "repair signing window closed")
		}
		return m.Validate(e, now)
	}
	if err := current(); err != nil {
		return empty, err
	}
	scope, name, err := draftRepairPath(a.Scope, a.EpochID, a.Run)
	if err != nil {
		return empty, err
	}
	dir, err := s.openRunDir(scope, name, true)
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	resume := func() (contracts.DraftRepair, error) {
		return s.ResumeServiceDraftRepair(ctx, e, m, a, fresh, clock().UTC())
	}
	if _, err := dir.Lstat(artifactName); err == nil {
		return resume()
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}

	// Exclusive creation distinguishes the winner even for identical requests.
	// An incomplete file also consumes this slot. Never unlink it on error.
	payload, err := fresh.ServiceSigningBytes(e)
	if err != nil {
		return empty, err
	}
	f, err := dir.OpenFile("service-signing.sha256", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return resume()
	}
	if err != nil {
		return empty, err
	}
	_, writeErr := f.WriteString(contracts.SHA256(payload) + "\n")
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return empty, err
	}
	if err := syncDir(dir); err != nil {
		return empty, err
	}
	if _, err := dir.Lstat(artifactName); err == nil {
		return resume()
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	if err := current(); err != nil {
		return empty, err
	}
	signature, err := request(ctx, fresh)
	if err != nil {
		return empty, err
	}
	signed := fresh
	signed.Service.Signature = signature
	if err := current(); err != nil {
		return empty, err
	}
	if _, err := s.RecordServiceDraftRepair(ctx, e, m, a, signed); err != nil {
		return empty, err
	}
	return resume()
}

// CheckNoDraftRepair rejects even a partial signing reservation. A missing
// Temporal child does not rule out an interrupted owner or service decision.
func (s Store) CheckNoDraftRepair(ctx context.Context, original contracts.Admission) error {
	if _, err := s.Read(ctx, original); err != nil {
		return err
	}
	scope, name, err := draftRepairPath(original.Scope, original.EpochID, original.Run)
	if err != nil {
		return err
	}
	dir, err := s.openRunDir(scope, name, false)
	if errors.Is(err, os.ErrNotExist) {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	dir.Close()
	return contracts.Reject(contracts.CodeConflict, "a correction may already be in progress")
}
