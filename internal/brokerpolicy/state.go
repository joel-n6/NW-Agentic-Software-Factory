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
	DirectoryFormat string `json:"directory_format,omitempty"`
	// The root-owned mapping is never serialized into the original checkpoint.
	migration            *DirectoryMigration
	SchemaVersion        int        `json:"schema_version"`
	DirectorySHA256      string     `json:"directory_sha256"`
	GuardDirectorySHA256 string     `json:"guard_directory_sha256"`
	Pool                 spend.Pool `json:"pool"`
}

type Policy struct {
	controllerUID          uint32
	path                   string
	guardPath              string
	state                  os.FileInfo
	config                 configuration
	inspectWorkerACL       func(*os.File) bool
	inspectClosedLaunchACL func(*os.File) bool
}

// Initialize fixes the cap once for a new state and independent guard
// directory. Neither path can be initialized again after an interrupted setup.
func Initialize(path, guardPath string, limitMicroUSD int64) error {
	return initialize(path, guardPath, limitMicroUSD, false)
}

// InitializeAPFS creates a dedicated macOS broker without any device-number pins.
func InitializeAPFS(path, guardPath string, limitMicroUSD int64) error {
	return initialize(path, guardPath, limitMicroUSD, true)
}

func initialize(path, guardPath string, limitMicroUSD int64, apfs bool) error {
	if limitMicroUSD <= 0 {
		return errors.New("broker requires a positive spending limit")
	}
	if !independentDirectories(path, guardPath) {
		return errCheckpoint
	}
	root, _, err := openPrivateRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	id, err := spend.BrokerDirectoryDigest(root, apfs)
	if err != nil {
		return err
	}
	anchor, _, err := openPrivateRoot(guardPath)
	if err != nil {
		return errCheckpoint
	}
	defer anchor.Close()
	guardID, err := spend.BrokerDirectoryDigest(anchor, apfs)
	if err != nil {
		return errCheckpoint
	}
	if _, err := root.Lstat(approvalLockName); !errors.Is(err, os.ErrNotExist) {
		return spend.ErrUnavailable
	}
	if _, err := anchor.Lstat(guardName); !errors.Is(err, os.ErrNotExist) {
		return errCheckpoint
	}
	// Reserve the independent directory before creating any new local budget.
	// Returning with the marker present fences resets even if state is erased.
	if err := createLock(anchor, guardLockName); err != nil {
		return errCheckpoint
	}
	if anchor.Mkdir(ClosedLaunchDirectory, 0o700) != nil || syncDirectory(anchor) != nil {
		return errCheckpoint
	}
	closures, err := anchor.OpenRoot(ClosedLaunchDirectory)
	if err != nil {
		return errCheckpoint
	}
	defer closures.Close()
	closureID, err := spend.BrokerDirectoryDigest(closures, apfs)
	if err != nil {
		return errCheckpoint
	}
	// Fences both competing initialization and a failed or interrupted setup.
	if err := createLock(root, approvalLockName); err != nil {
		return spend.ErrUnavailable
	}
	pool, err := spend.Init(path, limitMicroUSD)
	if err != nil {
		return err
	}
	approved := []Grant{}
	if err := publish(root, approvalsName, approved, true); err != nil {
		return err
	}
	cfg := configuration{SchemaVersion: version, DirectorySHA256: id, GuardDirectorySHA256: guardID, Pool: pool}
	if apfs {
		cfg.DirectoryFormat = apfsFormat
	}
	configSHA, e1 := contracts.Digest(cfg)
	approvalsSHA, e2 := contracts.Digest(approved)
	ledgerSHA, e3 := spend.BrokerLedgerDigest(context.Background(), path, pool, cfg.stateDirectory())
	if errors.Join(e1, e2, e3) != nil {
		return errCheckpoint
	}
	if err := publish(anchor, guardName, checkpoint{
		SchemaVersion: version, ConfigSHA256: configSHA, ApprovalsSHA256: approvalsSHA, LedgerSHA256: ledgerSHA,
		ClosureDirectorySHA256: closureID,
		Revoked:                []revocation{},
		ClosedLaunchesByUID:    map[string]string{},
	}, true); err != nil {
		return err
	}
	return publish(root, configName, cfg, true)
}

func createLock(root *os.Root, name string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close(), syncDirectory(root))
}

// Open pins the operator's existing budget and state directory before serving.
func Open(ctx context.Context, path, guardPath string) (*Policy, error) {
	return open(ctx, path, guardPath, 0, nil, nil, false, nil)
}

// OpenDedicated restricts the installation to one controller UID distinct
// from the broker account. Native access inspectors govern cross-account
// journal reads and private closure records.
func OpenDedicated(ctx context.Context, path, guardPath string, controllerUID uint32, inspectWorkerACL, inspectClosedLaunchACL func(*os.File) bool) (*Policy, error) {
	if controllerUID == 0 || controllerUID == uint32(os.Geteuid()) || inspectWorkerACL == nil || inspectClosedLaunchACL == nil {
		return nil, spend.ErrUnavailable
	}
	return open(ctx, path, guardPath, controllerUID, inspectWorkerACL, inspectClosedLaunchACL, false, nil)
}

func open(ctx context.Context, path, guardPath string, controllerUID uint32, inspectWorkerACL, inspectClosedLaunchACL func(*os.File) bool, stable bool, migration *DirectoryMigration) (*Policy, error) {
	if !independentDirectories(path, guardPath) {
		return nil, errCheckpoint
	}
	root, info, err := openPrivateRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var cfg configuration
	if readJSON(root, configName, &cfg) != nil || cfg.SchemaVersion != version || !contracts.IsDigest(cfg.DirectorySHA256) ||
		!contracts.IsDigest(cfg.GuardDirectorySHA256) {
		return nil, spend.ErrUnavailable
	}
	if err := cfg.selectDirectories(stable, migration, controllerUID, path, guardPath); err != nil {
		return nil, err
	}
	anchor, err := openGuard(ctx, guardPath, cfg, inspectClosedLaunchACL)
	if err != nil {
		return nil, err
	}
	defer anchor.close()
	if err := anchor.verifyLedger(ctx, path, cfg); err != nil {
		return nil, err
	}
	approvals, err := loadApprovals(root)
	if err != nil {
		return nil, err
	}
	if err := anchor.verifyApprovals(approvals); err != nil {
		return nil, err
	}
	policy := &Policy{
		path: path, guardPath: guardPath, state: info, config: cfg, controllerUID: controllerUID,
		inspectWorkerACL: inspectWorkerACL, inspectClosedLaunchACL: inspectClosedLaunchACL,
	}
	for _, grant := range approvals {
		if !policy.controllerAllowed(grant.WorkerUID) {
			return nil, spend.ErrUnavailable
		}
	}
	return policy, nil
}

func (p *Policy) controllerAllowed(uid uint32) bool {
	return uid != 0 && (p.controllerUID == 0 || uid == p.controllerUID)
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
	anchor, err := openGuard(ctx, p.guardPath, p.config, p.inspectClosedLaunchACL)
	if err != nil {
		return err
	}
	defer anchor.close()
	lock, err := lockFile(ctx, root, approvalLockName)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := loadApprovals(root)
	if err != nil {
		return err
	}
	if err := anchor.verifyApprovals(current); err != nil {
		return err
	}
	if err := anchor.verifyLedger(ctx, p.path, p.config); err != nil {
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
		if !p.controllerAllowed(grant.WorkerUID) || grant.WorkerLivenessAuthority != WorkerAuthorityControllerJournal {
			return ErrDenied
		}
		if err := anchor.rejectRevoked(grant.Launch); err != nil {
			return err
		}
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
		if err := anchor.rejectClosedBeforeApproval(grant.WorkerUID, grant.Launch); err != nil {
			return err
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
	raw, err := encodeState(current)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return spend.ErrUnavailable
	}
	if err := anchor.advanceApprovals(contracts.SHA256(raw)); err != nil {
		return err
	}
	return publishStateBytes(root, approvalsName, raw, false)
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
	return readCheckedJSON(root, name, out, maxStateBytes, nil)
}

func readCheckedJSON(root *os.Root, name string, out any, maxBytes int, check func(*os.File, os.FileInfo) bool) error {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return spend.ErrUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info, 0o400) || info.Size() > int64(maxBytes) ||
		check != nil && !check(f, info) {
		return spend.ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || int64(len(raw)) != info.Size() || jsoninput.DecodeBounded(raw, out, maxBytes) != nil {
		return spend.ErrUnavailable
	}
	return nil
}

func owned(info os.FileInfo, perm os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm() == perm
}

func lockFile(ctx context.Context, root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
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
			actual, err := root.Lstat(name)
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

func encodeState(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, spend.ErrUnavailable
	}
	if len(raw) > maxStateBytes {
		return nil, spend.ErrExhausted
	}
	return raw, nil
}

func publish(root *os.Root, target string, value any, initialize bool) error {
	raw, err := encodeState(value)
	if err != nil {
		return err
	}
	return publishStateBytes(root, target, raw, initialize)
}

// publishStateBytes accepts a prevalidated encoding. After the checkpoint
// advances, only filesystem errors can prevent publication.
func publishStateBytes(root *os.Root, target string, raw []byte, initialize bool) error {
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
