package brokerpolicy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// The guard lives outside the state backup. Its digest changes before the
// mirror is updated. A lost update or stale restore therefore denies spending.
const (
	guardName     = "checkpoint.json"
	guardLockName = "checkpoint.lock"
)

var errCheckpoint = errors.New("broker spend checkpoint is missing or differs from local state; reconcile before serving")

type checkpoint struct {
	Budget                 *installedBudget  `json:"budget,omitempty"`
	SchemaVersion          int               `json:"schema_version"`
	ConfigSHA256           string            `json:"config_sha256"`
	ApprovalsSHA256        string            `json:"approvals_sha256"`
	LedgerSHA256           string            `json:"ledger_sha256"`
	ClosureDirectorySHA256 string            `json:"closure_directory_sha256"`
	Revoked                []revocation      `json:"revoked"`
	ClosedLaunchesByUID    map[string]string `json:"closed_launches_sha256_by_uid"`
}

type guard struct {
	root                   *os.Root
	closures               *os.Root
	inspectClosedLaunchACL func(*os.File) bool
	lock                   *os.File
	state                  checkpoint
}

func independentDirectories(state, anchor string) bool {
	nested := func(base, candidate string) bool {
		relative, err := filepath.Rel(base, candidate)
		return err != nil || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
	}
	return !nested(state, anchor) && !nested(anchor, state)
}

func openGuard(ctx context.Context, path string, cfg configuration, inspectClosedLaunchACL func(*os.File) bool) (*guard, error) {
	root, _, err := openPrivateRoot(path)
	if err != nil {
		return nil, errCheckpoint
	}
	guardPin := cfg.guardDirectory()
	id, err := spend.BrokerDirectoryDigest(root, guardPin.APFS)
	if err != nil || id != guardPin.SHA256 {
		root.Close()
		return nil, errCheckpoint
	}
	lock, err := lockFile(ctx, root, guardLockName)
	if err != nil {
		root.Close()
		return nil, err
	}
	current := &guard{root: root, lock: lock, inspectClosedLaunchACL: inspectClosedLaunchACL}
	pin, err := contracts.Digest(cfg)
	if err != nil || readJSON(root, guardName, &current.state) != nil || current.state.SchemaVersion != version || !current.state.Budget.valid() ||
		current.state.ConfigSHA256 != pin || !contracts.IsDigest(current.state.ApprovalsSHA256) ||
		!contracts.IsDigest(current.state.LedgerSHA256) || !validRevocations(current.state.Revoked) ||
		!validClosedLaunchPins(current.state.ClosedLaunchesByUID) {
		current.close()
		return nil, errCheckpoint
	}
	closurePath := filepath.Join(path, ClosedLaunchDirectory)
	closures, _, err := openPrivateRoot(closurePath)
	if err != nil {
		current.close()
		return nil, errCheckpoint
	}
	current.closures = closures
	closureID, err := spend.BrokerDirectoryDigest(closures, guardPin.APFS)
	if err != nil || !cfg.matchesClosure(current.state.ClosureDirectorySHA256, closureID) {
		current.close()
		return nil, errCheckpoint
	}
	// Confirm directory durability before accepting a checkpoint that survived
	// a lost reply from the previous writer.
	if syncDirectory(root) != nil {
		current.close()
		return nil, errCheckpoint
	}
	return current, nil
}

func (g *guard) close() {
	if g.closures != nil {
		g.closures.Close()
	}
	g.lock.Close()
	g.root.Close()
}

func (g *guard) verifyApprovals(approved []Grant) error {
	pin, err := contracts.Digest(approved)
	if err != nil || g.state.ApprovalsSHA256 != pin {
		return errCheckpoint
	}
	return nil
}

func (g *guard) verifyLedger(ctx context.Context, state string, cfg configuration) error {
	pin, err := spend.BrokerLedgerDigest(ctx, state, cfg.Pool, cfg.stateDirectory())
	if err != nil || g.state.LedgerSHA256 != pin {
		return errCheckpoint
	}
	return nil
}

func (g *guard) advanceLedger(current, next string) error {
	if current != g.state.LedgerSHA256 {
		return errCheckpoint
	}
	state := g.state
	state.LedgerSHA256 = next
	return publish(g.root, guardName, state, false)
}

func (g *guard) advanceApprovals(pin string) error {
	state := g.state
	state.ApprovalsSHA256 = pin
	return publish(g.root, guardName, state, false)
}
