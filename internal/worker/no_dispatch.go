package worker

import (
	"context"
	"errors"
	"os"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

const noDispatchFile = "no-dispatch.json"

// NoDispatch proves that an exact step was closed under the worker admission
// lock before any launch intent existed. It occupies no worker slot.
type NoDispatch struct {
	Ref        contracts.LaunchRef `json:"ref"`
	CallSHA256 string              `json:"call_sha256"`
	JournalID  string              `json:"journal_id"`
}

// FenceNoDispatch atomically wins against fresh Start or finds its existing
// reservation. A nil proof leaves the caller responsible for runner stop
// proof. Missing or partial records inside an existing reservation fail closed.
func (s Service) FenceNoDispatch(ctx context.Context, proof NoDispatch) (*NoDispatch, error) {
	if !proof.valid() {
		return nil, contracts.Reject(contracts.CodeInvalid, "invalid pre-dispatch fence")
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	root, err := openJournalRoot(s.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkNoDispatchJournal(root, proof.JournalID); err != nil {
		return nil, err
	}
	lock, err := lockJournal(ctx, root, capacityLock)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	key, err := stepKey(proof.Ref)
	if err != nil {
		return nil, err
	}
	if _, err := root.Lstat(key); errors.Is(err, os.ErrNotExist) {
		j, err := openStep(ctx, root, proof.Ref, journalCreate)
		if err != nil {
			return nil, err
		}
		defer j.close()
		if !j.fresh {
			return nil, journalError("worker step appeared while closing admission", nil)
		}
		if err := writeExclusive(j.dir, noDispatchFile, proof); err != nil {
			return nil, journalError("pre-dispatch fence is unconfirmed", err)
		}
		return &proof, nil
	} else if err != nil {
		return nil, journalError("cannot inspect worker step", err)
	}
	_ = lock.Close()
	j, err := openStep(ctx, root, proof.Ref, journalWrite)
	if err != nil {
		return nil, err
	}
	defer j.close()
	stored, err := readNoDispatch(j.dir, key)
	if errors.Is(err, os.ErrNotExist) {
		// Stop/Observe validate both existing immutable intent and receipt.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if stored != proof {
		return nil, contracts.Reject(contracts.CodeConflict, "worker step is closed for a different call")
	}
	if err := syncDir(root); err != nil {
		return nil, journalError("worker step fence durability is unconfirmed", err)
	}
	return &stored, nil
}

// StoredNoDispatch reads an existing fence without closing admission,
// creating a reservation, or creating a missing lock.
func (s Service) StoredNoDispatch(ctx context.Context, proof NoDispatch) (NoDispatch, error) {
	var empty NoDispatch
	if !proof.valid() {
		return empty, contracts.Reject(contracts.CodeInvalid, "invalid pre-dispatch fence")
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	root, err := openJournalRoot(s.Root)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	if err := checkNoDispatchJournal(root, proof.JournalID); err != nil {
		return empty, err
	}
	step, err := openStep(ctx, root, proof.Ref, journalRead)
	if err != nil {
		return empty, err
	}
	defer step.close()
	key, err := stepKey(proof.Ref)
	if err != nil {
		return empty, err
	}
	stored, err := loadNoDispatch(step.dir, key)
	if err != nil || stored != proof {
		return empty, contracts.WithCause(contracts.CodeConflict, "retained fence differs from the exact verification call", err)
	}
	return stored, nil
}

func checkNoDispatchJournal(root *os.Root, expected string) error {
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	id, err := journalID(root.Name(), actual)
	if err != nil || id != expected {
		return contracts.WithCause(contracts.CodeConflict, "pre-dispatch journal identity changed", err)
	}
	return nil
}

func (p NoDispatch) valid() bool {
	return p.Ref.Validate() == nil && contracts.IsDigest(p.CallSHA256) && contracts.IsDigest(p.JournalID)
}

func loadNoDispatch(dir *os.Root, key string) (NoDispatch, error) {
	var proof NoDispatch
	if err := readFile(dir, noDispatchFile, &proof); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return proof, err
		}
		return proof, journalError("cannot read pre-dispatch fence", err)
	}
	derived, err := stepKey(proof.Ref)
	if err != nil || !proof.valid() || derived != key {
		return proof, journalError("pre-dispatch fence failed identity verification", err)
	}
	for _, name := range []string{intentFile, receiptFile} {
		if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return proof, journalError("pre-dispatch fence coexists with launch state", err)
		}
	}
	return proof, nil
}

func readNoDispatch(dir *os.Root, key string) (NoDispatch, error) {
	proof, err := loadNoDispatch(dir, key)
	if err != nil {
		return proof, err
	}
	// Confirm the file contents and directory entry even after a lost sync reply.
	f, err := dir.OpenFile(noDispatchFile, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return proof, journalError("cannot pin pre-dispatch fence", err)
	}
	if err := errors.Join(f.Sync(), f.Close(), syncDir(dir)); err != nil {
		return proof, journalError("cannot confirm pre-dispatch fence durability", err)
	}
	return proof, nil
}
