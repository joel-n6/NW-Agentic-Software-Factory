package brokerpolicy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// RemountPlan is an offline observation. Only the installer may publish a
// mapping, after an administrator independently approves the entire plan.
type RemountPlan struct {
	PreviousDevice uint32             `json:"previous_device"`
	Checkpoint     string             `json:"checkpoint_sha256"`
	Mapping        DirectoryMigration `json:"mapping"`
}

// InspectRemount never searches for a device number. The operator supplies
// one documented pre-boot device shared by all three original directories.
func InspectRemount(ctx context.Context, state, guardPath string, uid, previous uint32, worker, closure func(*os.File) bool) (RemountPlan, error) {
	var none RemountPlan
	if previous == 0 || !independentDirectories(state, guardPath) {
		return none, errCheckpoint
	}
	s, _, err := openPrivateRoot(state)
	if err != nil {
		return none, errCheckpoint
	}
	defer s.Close()
	g, _, err := openPrivateRoot(guardPath)
	if err != nil {
		return none, errCheckpoint
	}
	defer g.Close()
	c, _, err := openPrivateRoot(filepath.Join(guardPath, ClosedLaunchDirectory))
	if err != nil {
		return none, errCheckpoint
	}
	defer c.Close()
	var cfg configuration
	var saved checkpoint
	if readJSON(s, configName, &cfg) != nil || cfg.DirectoryFormat != "" || readJSON(g, guardName, &saved) != nil {
		return none, errCheckpoint
	}
	proof := DirectoryMigration{Format: apfsFormat, ControllerUID: uid, BrokerUID: uint32(os.Geteuid()), Vault: "system", StatePath: state, GuardPath: guardPath, ConfigSHA256: saved.ConfigSHA256, LegacyClosure: saved.ClosureDirectorySHA256}
	var current uint64
	for _, d := range []struct {
		root *os.Root
		old  string
		pin  *string
	}{
		{s, cfg.DirectorySHA256, &proof.State}, {g, cfg.GuardDirectorySHA256, &proof.Guard}, {c, saved.ClosureDirectorySHA256, &proof.Closure},
	} {
		info, err := d.root.Stat(".")
		if err != nil {
			return none, errCheckpoint
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Ino == 0 || st.Dev == 0 || uint64(st.Dev) == uint64(previous) || current != 0 && current != uint64(st.Dev) {
			return none, errCheckpoint
		}
		current = uint64(st.Dev)
		if contracts.SHA256([]byte(fmt.Sprintf("factory-spend-dir-v1/%d/%d", previous, st.Ino))) != d.old {
			return none, errCheckpoint
		}
		*d.pin, err = spend.BrokerDirectoryDigest(d.root, true)
		if err != nil {
			return none, errCheckpoint
		}
	}
	// Reopen by path under normal APFS validation and compare the independent
	// checkpoint under its lock. No legacy write or budget initialization.
	p, err := OpenAPFS(ctx, state, guardPath, uid, worker, closure, &proof)
	if err != nil {
		return none, err
	}
	digest, err := contracts.Digest(saved)
	if err != nil {
		return none, errCheckpoint
	}
	err = p.withApprovals(ctx, func(locked *guard, _ []Grant) error {
		got, err := contracts.Digest(locked.state)
		if err != nil || got != digest {
			return errCheckpoint
		}
		return locked.verifyLedger(ctx, state, p.config)
	})
	if err != nil {
		return none, err
	}
	return RemountPlan{previous, digest, proof}, nil
}
