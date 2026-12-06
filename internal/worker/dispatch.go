package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// DispatchBinding is supplied by the trusted local operator to the model
// authorizer. The gateway and guest receive neither a path nor journal access.
type DispatchBinding struct {
	StateRoot     string `json:"state_root"`
	JournalSHA256 string `json:"journal_sha256"`
	RequestSHA256 string `json:"request_sha256"`
}

func (b DispatchBinding) Validate() error {
	if !filepath.IsAbs(b.StateRoot) || !contracts.IsDigest(b.JournalSHA256) || !contracts.IsDigest(b.RequestSHA256) {
		return contracts.Reject(contracts.CodeInvalid, "model dispatch requires the exact private journal and worker request")
	}
	return nil
}

// WithDispatch admits an effect under the exact worker step lock. Stop writes
// cancel_requested_at under the same lock before attempting a remote stop.
// The caller may lock its own spend ledger inside admit. No worker operation
// takes that ledger lock. A durable reservation won in admit remains booked.
func (b DispatchBinding) WithDispatch(ctx context.Context, ref contracts.LaunchRef, profileSHA256 string, expires time.Time, admit func() error) error {
	return b.WithProjectedDispatch(ctx, ref, profileSHA256, expires, nil, admit)
}

// WithProjectedDispatch independently checks an explicitly enrolled synthetic
// public-task projection against the persisted worker intent.
func (b DispatchBinding) WithProjectedDispatch(ctx context.Context, ref contracts.LaunchRef, profileSHA256 string, expires time.Time, task *contracts.PublicTaskBinding, admit func() error) error {
	return b.withDispatch(ctx, ref, profileSHA256, expires, task, uint32(os.Geteuid()), false, admit)
}

// WithBrokerDispatch lets the designated broker verify a controller's private
// journal via a read-only ACL. The broker opens the existing step lock without
// write access and requires an observed running launch. The reservation runs
// under the same lock that serializes durable cancellation.
func (b DispatchBinding) WithBrokerDispatch(ctx context.Context, ownerUID uint32, ref contracts.LaunchRef, profileSHA256 string, expires time.Time, task *contracts.PublicTaskBinding, admit func() error) error {
	if ownerUID == 0 || filepath.Clean(b.StateRoot) != b.StateRoot {
		return contracts.Reject(contracts.CodeInvalid, "broker dispatch requires a canonical journal under a non-root controller")
	}
	return b.withDispatch(ctx, ref, profileSHA256, expires, task, ownerUID, true, admit)
}

func (b DispatchBinding) withDispatch(ctx context.Context, ref contracts.LaunchRef, profileSHA256 string, expires time.Time, task *contracts.PublicTaskBinding, ownerUID uint32, broker bool, admit func() error) error {
	if err := b.Validate(); err != nil {
		return err
	}
	if err := ref.Validate(); err != nil {
		return err
	}
	root, err := openJournalRootForOwner(b.StateRoot, ownerUID)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		return journalError("cannot verify dispatch journal identity", err)
	}
	id, err := journalID(root.Name(), info)
	if err != nil || id != b.JournalSHA256 || broker && root.Name() != b.StateRoot {
		return contracts.WithCause(contracts.CodeConflict, "model dispatch journal differs from the approved journal", err)
	}
	crossAccount := broker && ownerUID != uint32(os.Geteuid())
	if crossAccount && !brokerReadOnly(root, ".") {
		return contracts.Reject(contracts.CodeConflict, "broker requires read-only access to the controller journal")
	}
	access := journalWrite
	if broker {
		access = journalRead
	}
	j, err := openStepForOwner(ctx, root, ref, access, ownerUID)
	if err != nil {
		return err
	}
	defer j.close()
	in, receipt, err := j.read(ref)
	if err != nil {
		return err
	}
	if in.RequestDigest != b.RequestSHA256 || !contracts.IsNativeKind(in.Request.Kind) || in.Request.ProfileSHA256 != profileSHA256 || in.Authorization == nil ||
		!receipt.LeaseOccupied || receipt.CancelRequestedAt != nil ||
		(receipt.State != contracts.LaunchRunning && receipt.State != contracts.LaunchUnknown) ||
		expires.After(in.Request.Deadline) || !time.Now().Before(expires) {
		return contracts.Reject(contracts.CodeConflict, "worker launch no longer permits a model dispatch")
	}
	if broker {
		if crossAccount && !brokerReadOnly(j.dir, ".", "lock", intentFile, receiptFile) {
			return contracts.Reject(contracts.CodeConflict, "broker requires read-only access to the worker step")
		}
		kind := contracts.KindReviewedCodex
		if task != nil {
			kind = contracts.KindPublicTaskCodex
		}
		if in.Request.Kind != kind || receipt.State != contracts.LaunchRunning || receipt.Observation == nil ||
			receipt.Observation.State != contracts.LaunchRunning {
			return contracts.Reject(contracts.CodeConflict, "broker dispatch requires a running reviewed provider launch")
		}
	}
	if (in.Request.PublicTask == nil) != (task == nil) {
		return contracts.Reject(contracts.CodeConflict, "model dispatch requires its enrolled public task")
	}
	if task != nil {
		actual, err := in.Request.PublicTask.Binding()
		if err != nil || actual != *task {
			return contracts.Reject(contracts.CodeConflict, "model dispatch public task differs from authorized worker intent")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return admit()
}

func brokerReadOnly(root *os.Root, names ...string) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	for _, name := range names {
		err := unix.Faccessat(int(dir.Fd()), name, unix.W_OK, unix.AT_EACCESS)
		if !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EPERM) {
			return false
		}
	}
	return true
}
