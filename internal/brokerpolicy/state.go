package brokerpolicy

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
	"golang.org/x/sys/unix"
)

const (
	configName       = "broker.json"
	approvalsName    = "approvals.json"
	approvalLockName = "approvals.lock"
	maxApprovals     = 96
	maxStateBytes    = 2 * 1024 * 1024
)

type configuration struct {
	SchemaVersion   int        `json:"schema_version"`
	DirectorySHA256 string     `json:"directory_sha256"`
	Pool            spend.Pool `json:"pool"`
}

type Policy struct {
	path   string
	state  os.FileInfo
	config configuration
}

// Initialize fixes the spending cap in a new state directory owned by the
// broker account. Opening the service always requires pre-existing state.
func Initialize(path string, limitMicroUSD int64) error {
	root, _, err := openPrivateRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	id, err := spend.BrokerLedgerIdentity(path)
	if err != nil {
		return err
	}
	if limitMicroUSD <= 0 {
		return errors.New("broker requires a positive spending limit")
	}
	// Fences both competing initialization and a failed or interrupted setup.
	f, err := root.OpenFile(approvalLockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return spend.ErrUnavailable
	}
	if err := errors.Join(f.Sync(), f.Close(), syncDirectory(root)); err != nil {
		return spend.ErrUnavailable
	}
	pool, err := spend.Init(path, limitMicroUSD)
	if err != nil {
		return err
	}
	if err := publish(root, approvalsName, []Grant{}, true); err != nil {
		return err
	}
	return publish(root, configName, configuration{SchemaVersion: version, DirectorySHA256: id, Pool: pool}, true)
}

// Open pins the operator's existing budget and state directory before serving.
func Open(ctx context.Context, path string) (*Policy, error) {
	root, info, err := openPrivateRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var cfg configuration
	if readJSON(root, configName, &cfg) != nil || cfg.SchemaVersion != version || !contracts.IsDigest(cfg.DirectorySHA256) {
		return nil, spend.ErrUnavailable
	}
	if err := spend.VerifyBrokerLedger(ctx, path, cfg.Pool, cfg.DirectorySHA256); err != nil {
		return nil, err
	}
	if _, err := loadApprovals(root); err != nil {
		return nil, err
	}
	return &Policy{path: path, state: info, config: cfg}, nil
}

// ApprovePlan publishes a group of exact grants together. This is an operator
// action under the broker account, outside the runtime listener. Repeating
// the same grant preserves the original and changing a launch or bearer
// already present stops the entire plan.
func (p *Policy) ApprovePlan(ctx context.Context, grants []Grant) error {
	if len(grants) == 0 || len(grants) > maxApprovals {
		return ErrDenied
	}
	root, err := p.open()
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockApprovals(ctx, root)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := loadApprovals(root)
	if err != nil {
		return err
	}
	byLaunch := make(map[contracts.LaunchRef]Grant, len(current)+len(grants))
	byBearer := make(map[string]Grant, len(current)+len(grants))
	for _, old := range current {
		byLaunch[old.Launch], byBearer[old.CredentialSHA256] = old, old
	}
	now := time.Now().UTC()
	original := len(current)
	for _, grant := range grants {
		if existing, ok := byLaunch[grant.Launch]; ok {
			want, e1 := contracts.Digest(existing)
			got, e2 := contracts.Digest(grant)
			if e1 != nil || e2 != nil || want != got {
				return spend.ErrConsumed
			}
			continue
		}
		if _, ok := byBearer[grant.CredentialSHA256]; ok {
			return spend.ErrConsumed
		}
		if _, _, err := grant.validate(p.config.Pool.LimitMicroUSD); err != nil || !now.Before(grant.Quote.ExpiresAt) {
			return ErrDenied
		}
		if len(current) >= maxApprovals {
			return spend.ErrExhausted
		}
		byLaunch[grant.Launch], byBearer[grant.CredentialSHA256] = grant, grant
		current = append(current, grant)
	}
	if ctx.Err() != nil {
		return spend.ErrUnavailable
	}
	if len(current) == original {
		return nil
	}
	return publish(root, approvalsName, current, false)
}

func (p *Policy) open() (*os.Root, error) {
	root, info, err := openPrivateRoot(p.path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(p.state, info) {
		root.Close()
		return nil, spend.ErrUnavailable
	}
	return root, nil
}

func openPrivateRoot(path string) (*os.Root, os.FileInfo, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || canonical != path {
		return nil, nil, spend.ErrUnavailable
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !owned(info, 0o700) {
		return nil, nil, spend.ErrUnavailable
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, spend.ErrUnavailable
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, nil, spend.ErrUnavailable
	}
	return root, opened, nil
}

func loadApprovals(root *os.Root) ([]Grant, error) {
	var grants []Grant
	if err := readJSON(root, approvalsName, &grants); err != nil || grants == nil || len(grants) > maxApprovals {
		return nil, spend.ErrUnavailable
	}
	launches := make(map[contracts.LaunchRef]bool, len(grants))
	bearers := make(map[string]bool, len(grants))
	for _, grant := range grants {
		if grant.Launch.Validate() != nil || !contracts.IsDigest(grant.CredentialSHA256) || launches[grant.Launch] || bearers[grant.CredentialSHA256] {
			return nil, spend.ErrUnavailable
		}
		launches[grant.Launch], bearers[grant.CredentialSHA256] = true, true
	}
	return grants, nil
}

func readJSON(root *os.Root, name string, out any) error {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return spend.ErrUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info, 0o400) || info.Size() > maxStateBytes {
		return spend.ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxStateBytes+1))
	if err != nil || int64(len(raw)) != info.Size() || jsoninput.DecodeBounded(raw, out, maxStateBytes) != nil {
		return spend.ErrUnavailable
	}
	return nil
}

func owned(info os.FileInfo, perm os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm() == perm
}

func lockApprovals(ctx context.Context, root *os.Root) (*os.File, error) {
	f, err := root.OpenFile(approvalLockName, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, spend.ErrUnavailable
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info, 0o600) {
		f.Close()
		return nil, spend.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			actual, err := root.Lstat(approvalLockName)
			if err == nil && os.SameFile(actual, info) {
				return f, nil
			}
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			break
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	f.Close()
	return nil, spend.ErrUnavailable
}

func publish(root *os.Root, target string, value any, initialize bool) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > maxStateBytes {
		return spend.ErrUnavailable
	}
	name := ".broker-" + rand.Text()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o400)
	if err != nil {
		return spend.ErrUnavailable
	}
	defer root.Remove(name)
	_, err = f.Write(raw)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return spend.ErrUnavailable
	}
	if initialize {
		err = root.Link(name, target)
	} else {
		err = root.Rename(name, target)
	}
	if err != nil || syncDirectory(root) != nil {
		return spend.ErrUnavailable
	}
	return nil
}

func syncDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
