package brokerpolicy

import (
	"context"
	"os"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

const apfsFormat = "apfs-v1"

// DirectoryMigration is published by the offline system installer only.
// ConfigSHA256 binds both legacy directory pins and the original pool and cap.
// The immutable pins are independent of subsequent legitimate ledger advances.
type DirectoryMigration struct {
	Format        string `json:"format"`
	ControllerUID uint32 `json:"controller_uid"`
	BrokerUID     uint32 `json:"broker_uid"`
	Vault         string `json:"vault"`
	StatePath     string `json:"state_path"`
	GuardPath     string `json:"guard_path"`
	ConfigSHA256  string `json:"config_sha256"`
	LegacyClosure string `json:"legacy_closure"`
	State         string `json:"state"`
	Guard         string `json:"guard"`
	Closure       string `json:"closure"`
}

func (c *configuration) selectDirectories(stable bool, m *DirectoryMigration, uid uint32, state, guard string) error {
	if c.DirectoryFormat == apfsFormat && m == nil {
		return nil
	}
	if c.DirectoryFormat != "" || !stable && m != nil {
		return errCheckpoint
	}
	if !stable {
		return nil
	}
	if m == nil {
		return errCheckpoint
	}
	pin, err := contracts.Digest(*c)
	if err != nil || m.Format != apfsFormat || m.ControllerUID != uid || m.BrokerUID != uint32(os.Geteuid()) ||
		m.Vault != "system" || m.StatePath != state || m.GuardPath != guard || m.ConfigSHA256 != pin ||
		!contracts.IsDigest(m.LegacyClosure) || !contracts.IsDigest(m.State) || !contracts.IsDigest(m.Guard) || !contracts.IsDigest(m.Closure) {
		return errCheckpoint
	}
	saved := *m
	c.migration = &saved
	return nil
}

func (c configuration) stateDirectory() spend.BrokerDirectory {
	if m := c.migration; m != nil {
		return spend.BrokerDirectory{SHA256: m.State, APFS: true}
	}
	return spend.BrokerDirectory{SHA256: c.DirectorySHA256, APFS: c.DirectoryFormat == apfsFormat}
}
func (c configuration) guardDirectory() spend.BrokerDirectory {
	if m := c.migration; m != nil {
		return spend.BrokerDirectory{SHA256: m.Guard, APFS: true}
	}
	return spend.BrokerDirectory{SHA256: c.GuardDirectorySHA256, APFS: c.DirectoryFormat == apfsFormat}
}
func (c configuration) matchesClosure(stored, actual string) bool {
	if m := c.migration; m != nil {
		return m.LegacyClosure == stored && m.Closure == actual
	}
	return stored == actual
}

// OpenAPFS never consults the device number, even when a legacy mapping is missing.
func OpenAPFS(ctx context.Context, path, guardPath string, uid uint32, inspectWorker, inspectClosure func(*os.File) bool, m *DirectoryMigration) (*Policy, error) {
	if uid == 0 || uid == uint32(os.Geteuid()) || inspectWorker == nil || inspectClosure == nil {
		return nil, spend.ErrUnavailable
	}
	return open(ctx, path, guardPath, uid, inspectWorker, inspectClosure, true, m)
}

// CaptureMigration is used only by the stopped-service upgrade. OpenDedicated
// must first verify the old format. Revalidate both forms on the same opened
// directories under the checkpoint lock. Never rewrite the original records.
func (p *Policy) CaptureMigration(ctx context.Context) (DirectoryMigration, error) {
	var out DirectoryMigration
	if p.controllerUID == 0 || p.config.DirectoryFormat != "" || p.config.migration != nil {
		return out, errCheckpoint
	}
	err := p.withApprovals(ctx, func(g *guard, _ []Grant) error {
		state, err := p.open()
		if err != nil {
			return err
		}
		defer state.Close()
		if err = g.verifyLedger(ctx, p.path, p.config); err != nil {
			return err
		}
		out = DirectoryMigration{Format: apfsFormat, ControllerUID: p.controllerUID, BrokerUID: uint32(os.Geteuid()), Vault: "system",
			StatePath: p.path, GuardPath: p.guardPath, ConfigSHA256: g.state.ConfigSHA256, LegacyClosure: g.state.ClosureDirectorySHA256}
		for _, dir := range []struct {
			root *os.Root
			old  string
			dest *string
		}{
			{state, p.config.DirectorySHA256, &out.State}, {g.root, p.config.GuardDirectorySHA256, &out.Guard}, {g.closures, out.LegacyClosure, &out.Closure},
		} {
			old, err := spend.BrokerDirectoryDigest(dir.root, false)
			if err != nil || old != dir.old {
				return errCheckpoint
			}
			*dir.dest, err = spend.BrokerDirectoryDigest(dir.root, true)
			if err != nil {
				return errCheckpoint
			}
		}
		return nil
	})
	if err != nil {
		return DirectoryMigration{}, err
	}
	return out, nil
}
