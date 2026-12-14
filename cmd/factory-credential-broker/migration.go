package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokerpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const migrationName = "broker-directories.json"

func installedMigration(root string) (*brokerpolicy.DirectoryMigration, error) {
	f, err := os.OpenFile(filepath.Join(root, migrationName), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !secureRegular(info, 0) || info.Mode().Perm() != 0444 || !brokervault.CheckPrivateBrokerFileACL(f) {
		return nil, errors.New("unsafe directory migration record")
	}
	var record brokerpolicy.DirectoryMigration
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || jsoninput.Decode(data, &record) != nil {
		return nil, errors.New("invalid directory migration record")
	}
	return &record, nil
}

func installedPolicy(ctx context.Context, uid uint32, m *brokerpolicy.DirectoryMigration) (*brokerpolicy.Policy, error) {
	return brokerpolicy.OpenAPFS(ctx, filepath.Join(base, "state"), guardPath, uid, brokervault.CheckWorkerJournalACL, brokervault.CheckPrivateBrokerFileACL, m)
}

// The offline installer runs the reviewed staged executable as the broker user.
// This operation cannot serve requests, alter funding or access a provider.
// The installer alone publishes the proof; this process has no write access
// to the installation directory.
func inspectUpgrade(ctx context.Context, previous uint32) error {
	if os.Geteuid() == 0 || os.Geteuid() != os.Getuid() {
		return errors.New("expected unprivileged broker")
	}
	uid, err := enrolledController(base, os.Geteuid())
	if err != nil {
		return err
	}
	system, err := systemKeychainMode(base)
	if err != nil || !system {
		return errors.New("expected System Keychain installation")
	}
	state := filepath.Join(base, "state")
	m, err := installedMigration(base)
	if err != nil {
		return err
	}
	if previous != 0 {
		plan, err := brokerpolicy.InspectRemount(ctx, state, guardPath, uid, previous, brokervault.CheckWorkerJournalACL, brokervault.CheckPrivateBrokerFileACL)
		if err != nil {
			return err
		}
		if m != nil && *m != plan.Mapping {
			return errors.New("existing directory proof differs")
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	}
	if m == nil && emptyPolicyDirectories(state, guardPath) {
		return json.NewEncoder(os.Stdout).Encode(nil)
	}
	if _, err = installedPolicy(ctx, uid, m); err == nil {
		return json.NewEncoder(os.Stdout).Encode(m)
	}
	if m != nil {
		return err
	}
	// Only a verified, still matching legacy installation may be captured.
	legacy, err := brokerpolicy.OpenDedicated(ctx, state, guardPath, uid, brokervault.CheckWorkerJournalACL, brokervault.CheckPrivateBrokerFileACL)
	if err != nil {
		return err
	}
	record, err := legacy.CaptureMigration(ctx)
	if err != nil {
		return err
	}
	if _, err = installedPolicy(ctx, uid, &record); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(record)
}
