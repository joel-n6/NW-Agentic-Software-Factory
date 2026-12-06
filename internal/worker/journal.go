package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	intentFile  = "intent.json"
	receiptFile = "receipt.json"
)

type journal struct {
	dir   *os.Root
	lock  *os.File
	fresh bool
	owner uint32
}

type stepIdentity struct {
	Scope  contracts.Scope  `json:"scope"`
	Run    contracts.RunRef `json:"run"`
	StepID string           `json:"step_id"`
}

// ValidateRoot checks the private, operator-owned journal path without creating
// a lock, directory, or launch reservation.
func ValidateRoot(path string) error {
	_, _, err := validateRoot(path)
	return err
}

// JournalID binds managed activities to the exact local directory verified
// at enrollment. Renaming or replacing it requires operator reconciliation.
func JournalID(path string) (string, error) {
	canonical, info, err := validateRoot(path)
	if err != nil {
		return "", err
	}
	return journalID(canonical, info)
}

func journalID(canonical string, info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", contracts.Reject(contracts.CodeInvalid, "cannot verify private worker journal identity")
	}
	return contracts.Digest(struct {
		Path   string
		Device uint64
		Inode  uint64
	}{canonical, uint64(stat.Dev), uint64(stat.Ino)})
}

func validateRoot(path string) (string, os.FileInfo, error) {
	return validateRootForOwner(path, uint32(os.Geteuid()))
}

func validateRootForOwner(path string, owner uint32) (string, os.FileInfo, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || path == string(filepath.Separator) {
		return "", nil, contracts.Reject(contracts.CodeInvalid, "worker journal requires an absolute private directory")
	}
	info, err := os.Lstat(path)
	if err != nil || !privateDirectoryForOwner(info, owner) {
		return "", nil, contracts.WithCause(contracts.CodeInvalid, "worker journal root must be an existing private directory owned by the operator", err)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, contracts.WithCause(contracts.CodeInvalid, "cannot resolve worker journal root", err)
	}
	for dir := canonical; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", nil, contracts.Reject(contracts.CodeInvalid, "worker journal must be outside Git worktrees")
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", nil, contracts.WithCause(contracts.CodeInvalid, "cannot verify worker journal ancestry", err)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return canonical, info, nil
}

type journalAccess uint8

const (
	journalRead journalAccess = iota
	journalWrite
	journalCreate
)

func openJournal(ctx context.Context, path string, ref contracts.LaunchRef, access journalAccess) (*journal, error) {
	root, err := openJournalRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openStep(ctx, root, ref, access)
}

func openJournalRoot(path string) (*os.Root, error) {
	return openJournalRootForOwner(path, uint32(os.Geteuid()))
}

func openJournalRootForOwner(path string, owner uint32) (*os.Root, error) {
	path, info, err := validateRootForOwner(path, owner)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, journalError("cannot open worker journal root", err)
	}
	rootDir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, journalError("cannot pin worker journal root", err)
	}
	actual, err := rootDir.Stat()
	rootDir.Close()
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, journalError("worker journal root changed while opening", err)
	}
	return root, nil
}

func stepKey(ref contracts.LaunchRef) (string, error) {
	return contracts.Digest(stepIdentity{Scope: ref.Scope, Run: ref.Run, StepID: ref.StepID})
}

func openStep(ctx context.Context, root *os.Root, ref contracts.LaunchRef, access journalAccess) (*journal, error) {
	return openStepForOwner(ctx, root, ref, access, uint32(os.Geteuid()))
}

func openStepForOwner(ctx context.Context, root *os.Root, ref contracts.LaunchRef, access journalAccess, owner uint32) (*journal, error) {
	key, err := stepKey(ref)
	if err != nil {
		return nil, err
	}
	fresh := false
	if access == journalCreate {
		err = root.Mkdir(key, 0o700)
		if err == nil {
			fresh = true
			if err := syncDir(root); err != nil {
				return nil, journalError("cannot durably record step reservation", err)
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, journalError("cannot reserve worker step", err)
		}
	}
	info, err := root.Lstat(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, contracts.Reject(contracts.CodeMissingLineage, "worker step has no journal reservation")
	}
	if err != nil || !privateDirectoryForOwner(info, owner) {
		return nil, journalError("worker step directory is inaccessible or unsafe", err)
	}
	dir, err := root.OpenRoot(key)
	if err != nil {
		return nil, journalError("cannot open worker step directory", err)
	}
	j := &journal{dir: dir, fresh: fresh, owner: owner}
	if err := j.acquire(ctx, info, access != journalRead); err != nil {
		j.close()
		return nil, err
	}
	return j, nil
}

func (j *journal) acquire(ctx context.Context, expected os.FileInfo, allowCreate bool) error {
	d, err := j.dir.Open(".")
	if err != nil {
		return journalError("cannot pin worker step directory", err)
	}
	actual, err := d.Stat()
	d.Close()
	if err != nil || !os.SameFile(expected, actual) {
		return journalError("worker step directory changed while opening", err)
	}
	j.lock, err = openJournalLock(ctx, j.dir, "lock", allowCreate, j.owner)
	return err
}

func lockJournal(ctx context.Context, dir *os.Root, name string) (*os.File, error) {
	return openJournalLock(ctx, dir, name, true, uint32(os.Geteuid()))
}

func openJournalLock(ctx context.Context, dir *os.Root, name string, allowCreate bool, owner uint32) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, journalError("invalid worker journal lock name", nil)
	}
	parent, err := dir.Open(".")
	if err != nil {
		return nil, journalError("cannot pin worker journal lock directory", err)
	}
	defer parent.Close()

	// Anchor openat to the pinned directory so O_NOFOLLOW also rejects
	// symlinks that point elsewhere within this journal.
	const openFlags = unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	// Concurrent O_CREAT opens without O_EXCL can fail with ENOENT on macOS.
	// Let one caller create the lock, then open the existing inode.
	flags := openFlags | unix.O_RDONLY
	if allowCreate {
		flags = openFlags | unix.O_RDWR | unix.O_CREAT | unix.O_EXCL
	}
	var fd int
	for {
		if err := ctx.Err(); err != nil {
			return nil, journalError("cannot open worker journal lock", err)
		}
		fd, err = unix.Openat(int(parent.Fd()), name, flags, 0o600)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if flags&unix.O_CREAT != 0 && errors.Is(err, unix.EEXIST) {
			flags = openFlags | unix.O_RDWR
			continue
		}
		break
	}
	if err != nil {
		return nil, journalError("cannot open worker journal lock", err)
	}
	f := os.NewFile(uintptr(fd), name)
	if err := acquireJournalLock(ctx, f, owner); err != nil {
		f.Close()
		return nil, err
	}
	held, statErr := f.Stat()
	current, pathErr := dir.Lstat(name)
	if statErr != nil || pathErr != nil || !os.SameFile(held, current) {
		f.Close()
		return nil, journalError("worker journal lock changed while acquiring", errors.Join(statErr, pathErr))
	}
	return f, nil
}

func acquireJournalLock(ctx context.Context, f *os.File, owner uint32) error {
	info, err := f.Stat()
	if err != nil || !privateFileForOwner(info, owner) {
		return journalError("worker journal lock must be a private regular file", err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return journalError("worker journal lock wait ended before acquisition", err)
		}
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return journalError("cannot lock worker journal", err)
		}
		select {
		case <-ctx.Done():
			return journalError("worker journal lock wait ended before acquisition", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (j *journal) close() {
	if j.lock != nil {
		j.lock.Close()
	}
	j.dir.Close()
}

func (j *journal) initialize(in contracts.LaunchInvocation, receipt contracts.LaunchReceipt) error {
	if err := writeExclusive(j.dir, intentFile, in); err != nil {
		return journalError("cannot durably record launch intent", err)
	}
	if err := writeExclusive(j.dir, receiptFile, receipt); err != nil {
		return journalError("cannot durably record initial launch receipt", err)
	}
	return nil
}

func (j *journal) read(ref contracts.LaunchRef) (contracts.LaunchInvocation, contracts.LaunchReceipt, error) {
	return readJournalRecords(ref, func(name string, out any) error {
		return readFileForOwner(j.dir, name, out, j.owner)
	})
}

func readJournalRecords(ref contracts.LaunchRef, read func(string, any) error) (contracts.LaunchInvocation, contracts.LaunchReceipt, error) {
	var receipt contracts.LaunchReceipt
	in, err := readLaunchIntent(read)
	if err != nil {
		return in, receipt, err
	}
	if in.Request.PolicySHA256 != "" {
		if in.Authorization == nil {
			return in, receipt, journalError("managed launch intent is missing its allow decision", nil)
		}
		if err := in.Authorization.Validate(in.RequestDigest, in.Request.PolicySHA256); err != nil {
			return in, receipt, journalError("managed launch intent allow decision failed verification", err)
		}
	} else if in.Authorization != nil {
		return in, receipt, journalError("diagnostic launch intent contains unexpected authorization", nil)
	}
	if in.Request.Ref != ref {
		return in, receipt, contracts.Reject(contracts.CodeConflict, "worker step already has a different launch identity")
	}
	if err := read(receiptFile, &receipt); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return in, receipt, contracts.WithCause(contracts.CodeMissingLineage, "existing launch receipt is absent; reconcile before retry", err)
		}
		return in, receipt, journalError("existing launch has missing or invalid receipt; reconcile before retry", err)
	}
	if err := verifyReceipt(in, receipt); err != nil {
		return in, receipt, err
	}
	return in, receipt, nil
}

func readIntent(dir *os.Root) (contracts.LaunchInvocation, error) {
	return readIntentForOwner(dir, uint32(os.Geteuid()))
}

func readIntentForOwner(dir *os.Root, owner uint32) (contracts.LaunchInvocation, error) {
	return readLaunchIntent(func(name string, out any) error {
		return readFileForOwner(dir, name, out, owner)
	})
}

func readLaunchIntent(read func(string, any) error) (contracts.LaunchInvocation, error) {
	var in contracts.LaunchInvocation
	if err := read(intentFile, &in); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return in, contracts.WithCause(contracts.CodeMissingLineage, "existing reservation has no launch intent; reconcile before retry", err)
		}
		return in, journalError("existing worker reservation has missing or invalid intent; reconcile before retry", err)
	}
	want, err := in.Request.Invocation()
	if err != nil || want.RequestDigest != in.RequestDigest || want.UnitName != in.UnitName {
		return in, journalError("launch intent identity or digest failed verification", err)
	}
	return in, nil
}

func verifyReceipt(in contracts.LaunchInvocation, r contracts.LaunchReceipt) error {
	if r.SchemaVersion != contracts.Version || r.Ref != in.Request.Ref || r.RequestDigest != in.RequestDigest ||
		r.RunnerID != in.Request.RunnerID || r.BootID != in.Request.BootID || r.UnitName != in.UnitName ||
		r.Deadline != in.Request.Deadline || r.CheckedAt.Location() != time.UTC || r.CheckedAt.Before(in.Request.IssuedAt) ||
		(r.CancelRequestedAt != nil && (r.CancelRequestedAt.Location() != time.UTC ||
			r.CancelRequestedAt.Before(in.Request.IssuedAt) || r.CancelRequestedAt.After(r.CheckedAt))) {
		return journalError("persisted launch receipt failed identity or clock verification", nil)
	}
	if (in.Authorization == nil) != (r.Authorization == nil) ||
		(in.Authorization != nil && *in.Authorization != *r.Authorization) {
		return journalError("persisted launch receipt authorization differs from launch intent", nil)
	}
	if r.State == contracts.LaunchCancelPending && r.CancelRequestedAt == nil ||
		r.CancelRequestedAt != nil && r.State != contracts.LaunchCancelPending && r.State != contracts.LaunchStopped {
		return journalError("persisted cancellation state is inconsistent", nil)
	}
	if r.BrokerRevocationPending && (!in.Request.CredentialBroker || r.BrokerRevocationConfirmed ||
		r.LeaseOccupied && r.CancelRequestedAt == nil) ||
		r.BrokerRevocationConfirmed && (!in.Request.CredentialBroker || r.CancelRequestedAt == nil) {
		return journalError("persisted broker revocation state is inconsistent", nil)
	}
	proof := false
	if r.Observation != nil {
		if err := r.Observation.Validate(in); err != nil || r.Observation.ObservedAt.After(r.CheckedAt) {
			return journalError("persisted runner observation failed verification", err)
		}
		proof = r.Observation.StopProof.Complete()
	}
	switch r.State {
	case contracts.LaunchPending, contracts.LaunchRunning, contracts.LaunchUnknown, contracts.LaunchCancelPending:
		if !r.LeaseOccupied || proof {
			return journalError("persisted active launch lacks its occupied lease", nil)
		}
	case contracts.LaunchExited:
		if r.Observation == nil || r.Observation.State != contracts.LaunchExited || r.LeaseOccupied == proof {
			return journalError("persisted exit does not match runner evidence", nil)
		}
	case contracts.LaunchStopped:
		if r.LeaseOccupied || !proof {
			return journalError("persisted stop lacks complete runner proof", nil)
		}
	default:
		return journalError("unsupported persisted launch state", nil)
	}
	return nil
}

func (j *journal) save(r contracts.LaunchReceipt) error {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return journalError("cannot create worker receipt update name", err)
	}
	temp := ".receipt-" + hex.EncodeToString(random[:])
	if err := writeExclusive(j.dir, temp, r); err != nil {
		return journalError("cannot durably save worker receipt update", err)
	}
	defer j.dir.Remove(temp)
	if err := j.dir.Rename(temp, receiptFile); err != nil {
		return journalError("cannot atomically publish worker receipt", err)
	}
	if err := syncDir(j.dir); err != nil {
		return journalError("cannot confirm worker receipt durability", err)
	}
	return nil
}

func readFile(dir *os.Root, name string, out any) error {
	return readFileForOwner(dir, name, out, uint32(os.Geteuid()))
}

func readFileForOwner(dir *os.Root, name string, out any, owner uint32) error {
	f, err := dir.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !privateFileForOwner(info, owner) {
		return errors.New("worker journal file must be private and regular")
	}
	return decodeJournalFile(f, name, out)
}

func decodeJournalFile(input io.Reader, name string, out any) error {
	limit := jsoninput.MaxBytes
	intent, intentRecord := out.(*contracts.LaunchInvocation)
	if name == intentFile && intentRecord {
		limit = jsoninput.MaxDraftRepairBytes
	}
	raw, err := io.ReadAll(io.LimitReader(input, int64(limit)+1))
	if err != nil {
		return err
	}
	if limit == jsoninput.MaxDraftRepairBytes {
		return jsoninput.DecodeDraftRepair(raw, intent, func() bool { return jsoninput.IsDraftRepairTask(intent.Request.PublicTask) })
	}
	return jsoninput.Decode(raw, out)
}

func writeExclusive(dir *os.Root, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if intent, ok := value.(contracts.LaunchInvocation); ok && jsoninput.IsDraftRepairTask(intent.Request.PublicTask) &&
		len(data) > jsoninput.MaxDraftRepairBytes {
		return errors.New("draft repair launch intent exceeds its journal size limit")
	}
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	return errors.Join(writeErr, f.Sync(), f.Close(), syncDir(dir))
}

func syncDir(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func privateDirectory(info os.FileInfo) bool {
	return privateDirectoryForOwner(info, uint32(os.Geteuid()))
}

func privateDirectoryForOwner(info os.FileInfo, owner uint32) bool {
	return info != nil && info.IsDir() && info.Mode().Perm() == 0o700 && privateOwner(info, owner)
}

func privateFile(info os.FileInfo) bool {
	return privateFileForOwner(info, uint32(os.Geteuid()))
}

func privateFileForOwner(info os.FileInfo, owner uint32) bool {
	return info != nil && info.Mode().IsRegular() && privateOwner(info, owner)
}

func privateOwner(info os.FileInfo, owner uint32) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == owner && info.Mode().Perm()&0o077 == 0
}

func journalError(message string, err error) error {
	return contracts.WithCause(contracts.CodeUnknown, message, err)
}
