package providerconfig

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

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const settingsFile = "providers.json"
const maxBytes = jsoninput.MaxBytes

// Load reads the last complete owner settings. An empty private directory
// represents an installation with no provider connections configured.
func Load(path string) (Snapshot, error) {
	root, err := openRoot(path)
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	return load(root)
}

// Save compares an opaque revision while holding the installation settings
// lock and publishes one complete replacement. Re-saving earlier content
// still produces a new revision, so old editors cannot overwrite it.
func Save(ctx context.Context, path, expected string, config Config) (Snapshot, error) {
	return SaveWithPolicyApprovals(ctx, path, expected, config, nil)
}

func SaveWithPolicyApprovals(ctx context.Context, path, expected string, config Config, approvals []PolicyApproval) (Snapshot, error) {
	if err := config.Validate(); err != nil {
		return Snapshot{}, err
	}
	root, err := openRoot(path)
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return Snapshot{}, err
	}
	defer lock.Close()
	previous, err := load(root)
	if err != nil {
		return Snapshot{}, err
	}
	if previous.Revision != expected {
		return Snapshot{}, ErrConflict
	}
	if previous.Config.Budget != nil && config.Budget == nil {
		return Snapshot{}, ErrInvalid
	}
	if err := verifyPolicyChanges(previous, config, approvals); err != nil {
		return Snapshot{}, err
	}
	var revision [32]byte
	if _, err := rand.Read(revision[:]); err != nil {
		return Snapshot{}, err
	}
	next := Snapshot{Revision: hex.EncodeToString(revision[:]), Config: config}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > maxBytes {
		return Snapshot{}, ErrInvalid
	}
	// Persist the linked history first. A failed snapshot replacement leaves
	// an unreferenced file, never a committed change in History.
	next.Revision, err = recordSettings(ctx, root, previous, config, approvals, next.Revision)
	if err != nil {
		return Snapshot{}, err
	}
	raw, err = json.Marshal(next)
	if err != nil {
		return Snapshot{}, err
	}
	if err := writePrivate(ctx, root, settingsFile, raw); err != nil {
		return Snapshot{}, err
	}
	return next, nil
}

// writePrivate atomically publishes an owner record under the caller's lock.
func writePrivate(ctx context.Context, root *os.Root, target string, raw []byte) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	name := ".settings-write-" + hex.EncodeToString(nonce[:])
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.Rename(name, target); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// GuardSelection orders settings changes against a fresh durable reservation.
// The callback records the reservation without starting the external worker.
func GuardSelection(ctx context.Context, path string, scope contracts.Scope, pin contracts.ProviderSelection, reserve func() error) error {
	return GuardAttempt(ctx, path, scope, pin, 1, reserve)
}

// GuardAttempt rechecks the repository policy before a new worker reservation.
func GuardAttempt(ctx context.Context, path string, scope contracts.Scope, pin contracts.ProviderSelection, attempt int, reserve func() error) error {
	return guardAttempt(ctx, path, scope, pin, attempt, nil, reserve)
}

// GuardDelegatedRepair binds the sole correction to the signed settings
// revision. Admission verifies the service decision. The lock here orders
// revocation against a new reservation, never against journal readback.
func GuardDelegatedRepair(ctx context.Context, path string, scope contracts.Scope, pin contracts.ProviderSelection, revision string, reserve func() error) error {
	return guardAttempt(ctx, path, scope, pin, 2, &revision, reserve)
}

func guardAttempt(ctx context.Context, path string, scope contracts.Scope, pin contracts.ProviderSelection, attempt int, revision *string, reserve func() error) error {
	root, err := openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return err
	}
	defer lock.Close()
	settings, err := load(root)
	if err != nil {
		return err
	}
	if !settings.Allows(scope, pin) {
		return ErrDenied
	}
	if revision != nil && (!contracts.IsDigest(*revision) || settings.Revision != *revision ||
		pin.Revision != *revision || !settings.permitsRepair(scope)) {
		return ErrDenied
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b := settings.Config.Budget; b != nil {
		provider := ""
		if pin.RouteID == BrokerRoute {
			provider = "openai"
		}
		for _, limit := range b.Limits(provider, scope) {
			if attempt < 1 || attempt > 1+limit.Repairs {
				return ErrDenied
			}
		}
	}
	if b := settings.Config.Budget; b != nil && pin.RouteID == BrokerRoute {
		report, err := broker.Budget(ctx, nil)
		digest, e := contracts.Digest(b)
		if err != nil || e != nil || report.PolicySHA256 != digest {
			return ErrDenied
		}
	}
	return reserve()
}

func lockSettings(ctx context.Context, root *os.Root) (*os.File, error) {
	lock, err := openLock(root)
	if err != nil {
		return nil, err
	}
	var acquired bool
	defer func() {
		if !acquired {
			_ = lock.Close()
		}
	}()
	if !privateFile(lock) {
		return nil, ErrInvalid
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			acquired = true
			return lock, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func openLock(root *os.Root) (*os.File, error) {
	const name = ".providers.lock"
	const flags = os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	file, err := root.OpenFile(name, flags, 0)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	file, err = root.OpenFile(name, flags|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return root.OpenFile(name, flags, 0)
	}
	return file, err
}

func openRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrInvalid
	}
	if info, err := os.Lstat(path); err != nil || info.Mode() != os.ModeDir|0700 || !owned(info) {
		return nil, ErrInvalid
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, ErrInvalid
	}
	for ancestor := canonical; ; ancestor = filepath.Dir(ancestor) {
		if _, err := os.Lstat(filepath.Join(ancestor, ".git")); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrInvalid
		}
		if ancestor == filepath.Dir(ancestor) {
			break
		}
	}
	before, err := os.Lstat(canonical)
	if err != nil || before.Mode() != os.ModeDir|0700 || !owned(before) {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(before, opened) || opened.Mode() != os.ModeDir|0700 || !owned(opened) {
		root.Close()
		return nil, ErrInvalid
	}
	return root, nil
}

func load(root *os.Root) (Snapshot, error) {
	file, err := root.OpenFile(settingsFile, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{Config: Empty()}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	defer file.Close()
	if !privateFile(file) {
		return Snapshot{}, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	var snapshot Snapshot
	if err != nil || jsoninput.DecodeBounded(data, &snapshot, maxBytes) != nil ||
		!contracts.IsDigest(snapshot.Revision) || snapshot.Config.Validate() != nil {
		return Snapshot{}, ErrInvalid
	}
	return snapshot, nil
}

func owned(info os.FileInfo) bool {
	native, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(native.Uid) == uint64(os.Geteuid())
}

func privateFile(file *os.File) bool {
	info, err := file.Stat()
	if err != nil || info.Mode() != 0600 || !owned(info) {
		return false
	}
	return info.Sys().(*syscall.Stat_t).Nlink == 1
}

// ApplySavedBudget serializes an explicit policy change against concurrent
// edits and worker starts. A stale editor cannot replace a newer saved policy.
func ApplySavedBudget(ctx context.Context, path, revision, brokerRevision string) (*contracts.BudgetReport, error) {
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	saved, err := load(root)
	if err != nil {
		return nil, err
	}
	if saved.Revision != revision || saved.Config.Budget == nil {
		return nil, ErrConflict
	}
	return broker.Budget(ctx, &contracts.BudgetChange{Revision: brokerRevision, Policy: *saved.Config.Budget})
}

// GuardNoticeReceipt serializes a local delivery acknowledgment with settings
// replacement. It does not authorize a run. The callback must only record
// delivery in the supplied private directory and must not retain the root.
func GuardNoticeReceipt(ctx context.Context, path, revision string, record func(*os.Root) error) error {
	return guardSettingsRevision(ctx, path, revision, record)
}
func guardSettingsRevision(ctx context.Context, path, revision string, record func(*os.Root) error) error {
	if !contracts.IsDigest(revision) || record == nil {
		return ErrInvalid
	}
	return withSettingsLock(ctx, path, func(root *os.Root) error {
		s, err := load(root)
		if err != nil || s.Revision != revision {
			return ErrConflict
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return record(root)
	})
}

func withSettingsLock(ctx context.Context, path string, record func(*os.Root) error) error {
	root, err := openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return err
	}
	defer lock.Close()
	return record(root)
}
