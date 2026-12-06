// Package spend reserves synthetic qualification dispatch amounts against one
// operator-owned local pool. It records no prompts or upstream credentials.
package spend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	version         = 1
	maxReservations = 96
	maxPending      = 48
	ledgerName      = "reservations.json"
	lockName        = "reservations.lock"
)

var (
	ErrUnavailable = errors.New("spend reservation state unavailable")
	ErrConsumed    = errors.New("one-use launch or credential already consumed")
	ErrExhausted   = errors.New("spend reservation limit exhausted")
)

// Pool identifies a separately initialized local spending ceiling. Keep this
// identity in trusted configuration outside the ledger.
type Pool struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"pool_id"`
	LimitMicroUSD int64  `json:"limit_micro_usd"`
}

func (p Pool) valid() bool {
	return p.SchemaVersion == version && contracts.IsDigest(p.ID) && p.LimitMicroUSD > 0
}

type reservation struct {
	// Parent task allocations record the single approved callback before
	// the child can emit a permit; other reservation kinds omit this field.
	FundedCallbackID string    `json:"funded_callback_id,omitempty"`
	LaunchSHA256     string    `json:"launch_sha256"`
	CredentialSHA256 string    `json:"credential_sha256"`
	GrantSHA256      string    `json:"grant_sha256"`
	AmountMicroUSD   int64     `json:"amount_micro_usd"`
	ReservedAt       time.Time `json:"reserved_at"`
}

type ledger struct {
	Pool         Pool           `json:"pool"`
	Reservations []reservation  `json:"reservations"`
	Pending      []pendingFence `json:"pending,omitempty"`
}

// Init fences the path before writing the first ledger. A failed or interrupted
// initialization remains reserved. Serving never initializes or repairs state.
func Init(path string, limitMicroUSD int64) (Pool, error) {
	if limitMicroUSD <= 0 {
		return Pool{}, errors.New("pool requires a positive integer micro-USD limit")
	}
	root, err := privateRoot(path)
	if err != nil {
		return Pool{}, err
	}
	defer root.Close()
	if _, err := root.Lstat(ledgerName); !errors.Is(err, fs.ErrNotExist) {
		return Pool{}, ErrUnavailable
	}
	lock, err := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return Pool{}, ErrUnavailable
	}
	defer lock.Close()
	if err := errors.Join(lock.Sync(), syncDirectory(root)); err != nil {
		return Pool{}, ErrUnavailable
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Pool{}, ErrUnavailable
	}
	pool := Pool{SchemaVersion: version, ID: hex.EncodeToString(id[:]), LimitMicroUSD: limitMicroUSD}
	if err := publish(root, ledger{Pool: pool, Reservations: []reservation{}}, true); err != nil {
		return Pool{}, ErrUnavailable
	}
	return pool, nil
}

func withLedger(ctx context.Context, path string, pool Pool, operation func(*os.Root, ledger, int64) error) error {
	root, err := privateRoot(path)
	if err != nil {
		return ErrUnavailable
	}
	defer root.Close()
	lock, err := root.OpenFile(lockName, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrUnavailable
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !privateFile(info) {
		return ErrUnavailable
	}
	if err := acquire(ctx, lock); err != nil {
		return ErrUnavailable
	}
	pathInfo, err := root.Lstat(lockName)
	if err != nil || !os.SameFile(info, pathInfo) {
		return ErrUnavailable
	}
	var current ledger
	f, err := root.OpenFile(ledgerName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrUnavailable
	}
	defer f.Close()
	if err := decodePrivate(f, &current); err != nil || !pool.valid() || current.Pool != pool || current.Reservations == nil ||
		len(current.Reservations) > maxReservations || len(current.Pending) > maxPending {
		return ErrUnavailable
	}
	left := pool.LimitMicroUSD
	seenLaunches, seenCredentials := map[string]bool{}, map[string]bool{}
	for _, old := range current.Reservations {
		if (old.FundedCallbackID != "" && !contracts.IsDigest(old.FundedCallbackID)) || !contracts.IsDigest(old.LaunchSHA256) || !contracts.IsDigest(old.CredentialSHA256) || !contracts.IsDigest(old.GrantSHA256) ||
			old.ReservedAt.Location() != time.UTC || old.ReservedAt.IsZero() ||
			old.AmountMicroUSD <= 0 || old.AmountMicroUSD > left || seenLaunches[old.LaunchSHA256] || seenCredentials[old.CredentialSHA256] {
			return ErrUnavailable
		}
		left -= old.AmountMicroUSD
		seenLaunches[old.LaunchSHA256], seenCredentials[old.CredentialSHA256] = true, true
	}
	pendingLaunches, pendingCredentials := map[string]bool{}, map[string]bool{}
	for _, row := range current.Pending {
		if !row.valid() || pendingLaunches[row.LaunchSHA256] || pendingCredentials[row.CredentialSHA256] {
			return ErrUnavailable
		}
		pendingLaunches[row.LaunchSHA256], pendingCredentials[row.CredentialSHA256] = true, true
	}
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	return operation(root, current, left)
}

func (g Grant) reserve(ctx context.Context, path string, now func() time.Time, launchDigest, grantDigest string, pending *pendingFence) error {
	expiresAt := g.ExpiresAt
	if pending != nil && pending.ExpiresAt.Before(expiresAt) {
		expiresAt = pending.ExpiresAt
	}
	return withLedger(ctx, path, g.Pool, func(root *os.Root, current ledger, left int64) error {
		if pending != nil && !pending.matchesDirectory(root) {
			return ErrUnavailable
		}
		observed := now().UTC()
		if observed.Before(g.NotBefore) || !observed.Before(expiresAt) {
			return ErrUnavailable
		}
		for _, old := range current.Reservations {
			if old.LaunchSHA256 == launchDigest || old.CredentialSHA256 == g.CredentialSHA256 {
				return ErrConsumed
			}
		}
		found := false
		for _, row := range current.Pending {
			if row.LaunchSHA256 != launchDigest && row.CredentialSHA256 != g.CredentialSHA256 {
				continue
			}
			if pending == nil || *pending != row {
				return ErrConsumed
			}
			found = true
		}
		if pending != nil && !found {
			return ErrUnavailable
		}
		if err := appendReservation(root, current, left, reservation{
			LaunchSHA256: launchDigest, CredentialSHA256: g.CredentialSHA256, GrantSHA256: grantDigest,
			AmountMicroUSD: g.WorstCaseMicroUSD, ReservedAt: observed,
		}); err != nil {
			return err
		}
		// The lock wait or durable write may outlast either deadline.
		// Keep the reservation and withhold permission when the window closes.
		if observed := now().UTC(); observed.Before(g.NotBefore) || !observed.Before(expiresAt) {
			return ErrUnavailable
		}
		return nil
	})
}

func appendReservation(root *os.Root, current ledger, left int64, row reservation) error {
	if row.AmountMicroUSD > left || len(current.Reservations) == maxReservations {
		return ErrExhausted
	}
	current.Reservations = append(current.Reservations, row)
	if err := publish(root, current, false); err != nil {
		return ErrUnavailable
	}
	return nil
}

func encodeLedger(current ledger) ([]byte, error) {
	raw, err := json.Marshal(current)
	if err != nil || len(raw) > jsoninput.MaxBytes {
		return nil, ErrUnavailable
	}
	return raw, nil
}

func publish(root *os.Root, current ledger, initialize bool) error {
	raw, err := encodeLedger(current)
	if err != nil {
		return err
	}
	return publishLedgerBytes(root, raw, initialize)
}

func publishLedgerBytes(root *os.Root, raw []byte, initialize bool) error {
	name := ".pending-" + rand.Text()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, err = f.Write(raw)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if initialize {
		err = root.Link(name, ledgerName)
	} else {
		err = root.Rename(name, ledgerName)
	}
	if err != nil {
		return err
	}
	return syncDirectory(root)
}

func acquire(ctx context.Context, file *os.File) error {
	wait := time.NewTicker(10 * time.Millisecond)
	defer wait.Stop()
	for ctx.Err() == nil {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait.C:
		}
	}
	return ctx.Err()
}

func privateRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) == string(filepath.Separator) {
		return nil, ErrUnavailable
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 || !owner(info) {
		return nil, ErrUnavailable
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	same, err := root.Stat(".")
	if err != nil || !os.SameFile(info, same) {
		root.Close()
		return nil, ErrUnavailable
	}
	return root, nil
}

func decodePrivate(f *os.File, value any) error {
	return decodePrivatePinned(f, "", value)
}

func decodePrivatePinned(f *os.File, sha256 string, value any) error {
	info, err := f.Stat()
	if err != nil {
		return pricingReadError(err)
	}
	if !privateFile(info) {
		return ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, jsoninput.MaxBytes+1))
	if err != nil {
		return pricingReadError(err)
	}
	if sha256 != "" && contracts.SHA256(raw) != sha256 {
		return contracts.Reject(contracts.CodeConflict, "private JSON differs from the reviewed SHA-256 digest")
	}
	return jsoninput.Decode(raw, value)
}

func privateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0 && owner(info)
}

func owner(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func syncDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
