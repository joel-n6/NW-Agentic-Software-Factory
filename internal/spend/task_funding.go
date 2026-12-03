package spend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var errUnfunded = errors.New("exact task funding is absent from the owner pool")

// TaskFundingReceipt identifies a durable charge against the owner's aggregate
// pool. A child pool cannot attest its own funding.
type TaskFundingReceipt struct {
	taskAllocation
	AllocationSHA256 string    `json:"allocation_sha256"`
	ReservedAt       time.Time `json:"reserved_at"`
}

type taskAllocation struct {
	SchemaVersion            int    `json:"schema_version"`
	ParentPoolID             string `json:"parent_pool_id"`
	ParentDirectorySHA256    string `json:"parent_directory_sha256"`
	ChildPoolID              string `json:"child_pool_id"`
	ChildDirectorySHA256     string `json:"child_directory_sha256"`
	LaunchSHA256             string `json:"launch_sha256"`
	ReleaseSHA256            string `json:"release_sha256"`
	EnrollmentSHA256         string `json:"enrollment_sha256"`
	EnrollmentContractSHA256 string `json:"enrollment_contract_sha256"`
	ReservedMicroUSD         int64  `json:"reserved_micro_usd"`
}

// FundTask reserves the whole quote in an independent parent pool. A retry
// after a lost reply reads back the original row for the exact allocation.
func FundTask(ctx context.Context, parentPath string, parent Pool, childPath string, e PendingEnrollment, releaseSHA, enrollmentSHA string) (TaskFundingReceipt, error) {
	// Recover a prior debit even after its child has run or its window has
	// closed. Receipt recovery cannot mint a permit or refresh a deadline.
	prior, err := VerifyTaskFunding(ctx, parentPath, parent, childPath, e, releaseSHA, enrollmentSHA)
	if !errors.Is(err, errUnfunded) {
		return prior, err
	}
	if err := CheckFundedActivation(ctx, childPath, e); err != nil {
		return TaskFundingReceipt{}, err
	}
	return taskFunding(ctx, parentPath, parent, childPath, e, releaseSHA, enrollmentSHA, true, nil)
}

// VerifyTaskFunding reopens the owner ledger and returns the exact prior debit.
// It cannot make a reservation, even when the parent still has capacity.
func VerifyTaskFunding(ctx context.Context, parentPath string, parent Pool, childPath string, e PendingEnrollment, releaseSHA, enrollmentSHA string) (TaskFundingReceipt, error) {
	return taskFunding(ctx, parentPath, parent, childPath, e, releaseSHA, enrollmentSHA, false, nil)
}

// FundingAuthority is supplied by the operator after verifying the pinned
// receipt against the independent aggregate ledger. It stores no bearer.
type FundingAuthority struct {
	State   string
	Pool    Pool
	Receipt TaskFundingReceipt
}

type fundingDispatch struct {
	receipt  TaskFundingReceipt
	callback string
}

// claim records an approved callback before the child can issue any permit.
// Loss after this write is an uncertain dispatch and cannot open a retry.
func (a FundingAuthority) claim(ctx context.Context, childPath string, e PendingEnrollment, callbackID string) error {
	if !contracts.IsDigest(callbackID) {
		return ErrUnavailable
	}
	_, err := taskFunding(ctx, a.State, a.Pool, childPath, e, a.Receipt.ReleaseSHA256, a.Receipt.EnrollmentSHA256, false,
		&fundingDispatch{receipt: a.Receipt, callback: callbackID})
	return err
}

func separatePoolPaths(a, b string) bool {
	first, err := filepath.EvalSymlinks(a)
	if err != nil || !filepath.IsAbs(first) {
		return false
	}
	second, err := filepath.EvalSymlinks(b)
	if err != nil || !filepath.IsAbs(second) {
		return false
	}
	sep := string(filepath.Separator)
	return first != second && !strings.HasPrefix(first+sep, second+sep) && !strings.HasPrefix(second+sep, first+sep)
}

func fundingDirectory(root *os.Root) (string, error) {
	info, err := root.Stat(".")
	if err != nil {
		return "", ErrUnavailable
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ErrUnavailable
	}
	return contracts.SHA256([]byte(fmt.Sprintf("factory-spend-dir-v1/%d/%d", stat.Dev, stat.Ino))), nil
}

func taskFunding(ctx context.Context, path string, parent Pool, childPath string, e PendingEnrollment, releaseSHA, enrollmentSHA string, create bool, dispatch *fundingDispatch) (TaskFundingReceipt, error) {
	if !separatePoolPaths(path, childPath) {
		return TaskFundingReceipt{}, errors.New("parent and child spending pools must be independent")
	}
	if e.FundedPublicTask == nil || !contracts.IsDigest(releaseSHA) || !contracts.IsDigest(enrollmentSHA) || parent.ID == e.Terms.Pool.ID {
		return TaskFundingReceipt{}, errors.New("funding requires an exact funded task release, enrollment, and independent parent pool")
	}
	if err := e.validate(); err != nil {
		return TaskFundingReceipt{}, err
	}
	child, err := privateRoot(childPath)
	if err != nil {
		return TaskFundingReceipt{}, err
	}
	defer child.Close()
	childDir, err := fundingDirectory(child)
	if err != nil {
		return TaskFundingReceipt{}, err
	}
	terms := e.Terms
	launch, err := contracts.Digest(terms.Launch)
	if err != nil {
		return TaskFundingReceipt{}, err
	}
	contractSHA, err := contracts.Digest(e)
	if err != nil {
		return TaskFundingReceipt{}, err
	}
	var receipt TaskFundingReceipt
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	err = withLedger(ctx, path, parent, func(root *os.Root, current ledger, left int64) error {
		dir, err := fundingDirectory(root)
		if err != nil {
			return err
		}
		receipt.taskAllocation = taskAllocation{
			SchemaVersion: version, ParentPoolID: parent.ID, ParentDirectorySHA256: dir,
			ChildPoolID: terms.Pool.ID, ChildDirectorySHA256: childDir, LaunchSHA256: launch, ReleaseSHA256: releaseSHA,
			EnrollmentSHA256: enrollmentSHA, EnrollmentContractSHA256: contractSHA, ReservedMicroUSD: terms.WorstCaseMicroUSD,
		}
		receipt.AllocationSHA256, err = contracts.Digest(receipt.taskAllocation)
		if err != nil {
			return err
		}
		for i, old := range current.Reservations {
			if old.LaunchSHA256 == launch || old.CredentialSHA256 == terms.CredentialSHA256 {
				if old.LaunchSHA256 != launch || old.CredentialSHA256 != terms.CredentialSHA256 ||
					old.GrantSHA256 != receipt.AllocationSHA256 || old.AmountMicroUSD != receipt.ReservedMicroUSD {
					return ErrConsumed
				}
				receipt.ReservedAt = old.ReservedAt
				if dispatch == nil {
					return nil
				}
				if receipt != dispatch.receipt || old.FundedCallbackID != "" {
					return ErrConsumed
				}
				now := time.Now().UTC()
				if now.Before(terms.NotBefore) || !now.Before(terms.ExpiresAt) {
					return ErrUnavailable
				}
				current.Reservations[i].FundedCallbackID = dispatch.callback
				return publish(root, current, false)
			}
		}
		if !create {
			return errUnfunded
		}
		for _, pending := range current.Pending {
			if pending.LaunchSHA256 == launch || pending.CredentialSHA256 == terms.CredentialSHA256 {
				return ErrConsumed
			}
		}
		receipt.ReservedAt = time.Now().UTC()
		if receipt.ReservedAt.Before(terms.NotBefore) || !receipt.ReservedAt.Before(terms.ExpiresAt) {
			return ErrUnavailable
		}
		return appendReservation(root, current, left, reservation{
			LaunchSHA256: launch, CredentialSHA256: terms.CredentialSHA256, GrantSHA256: receipt.AllocationSHA256,
			AmountMicroUSD: receipt.ReservedMicroUSD, ReservedAt: receipt.ReservedAt,
		})
	})
	if err != nil {
		return TaskFundingReceipt{}, err
	}
	return receipt, nil
}
