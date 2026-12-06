package brokerpolicy

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"syscall"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// ClosedLaunchDirectory is the protected guard's per-controller namespace.
// Its contents are deliberately outside the restorable broker state directory.
const ClosedLaunchDirectory = "closed-launches"

const (
	maxUnfundedClosures = 96
	maxClosureBytes     = 8 * 1024
	maxClosureUIDs      = 4096
)

type closedLaunches struct {
	SchemaVersion int      `json:"schema_version"`
	WorkerUID     uint32   `json:"worker_uid"`
	LaunchSHA256s []string `json:"launch_sha256s"`
}

func closureUIDKey(uid uint32) string {
	return strconv.FormatUint(uint64(uid), 10)
}

func validClosedLaunchPins(pins map[string]string) bool {
	if pins == nil || len(pins) > maxClosureUIDs {
		return false
	}
	for key, digest := range pins {
		uid, err := strconv.ParseUint(key, 10, 32)
		if err != nil || uid == 0 || strconv.FormatUint(uid, 10) != key || !contracts.IsDigest(digest) {
			return false
		}
	}
	return true
}

func (g *guard) checkClosedLaunchFile(file *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1 && info.Mode() == 0o400 &&
		(g.inspectClosedLaunchACL == nil || g.inspectClosedLaunchACL(file))
}

// All access to the pin and its mirror holds the installation guard lock.
func (g *guard) loadClosedLaunches(uid uint32) (closedLaunches, error) {
	key := closureUIDKey(uid)
	recordsName := key + ".json"
	pin, indexed := g.state.ClosedLaunchesByUID[key]
	_, recordsErr := g.closures.Lstat(recordsName)
	if !indexed && errors.Is(recordsErr, os.ErrNotExist) {
		return closedLaunches{SchemaVersion: version, WorkerUID: uid, LaunchSHA256s: []string{}}, nil
	}
	var records closedLaunches
	if !indexed || recordsErr != nil ||
		readCheckedJSON(g.closures, recordsName, &records, maxClosureBytes, g.checkClosedLaunchFile) != nil ||
		records.SchemaVersion != version || records.WorkerUID != uid ||
		len(records.LaunchSHA256s) == 0 || len(records.LaunchSHA256s) > maxUnfundedClosures {
		return closedLaunches{}, spend.ErrUnavailable
	}
	seen := make(map[string]bool, len(records.LaunchSHA256s))
	for _, digest := range records.LaunchSHA256s {
		if !contracts.IsDigest(digest) || seen[digest] {
			return closedLaunches{}, spend.ErrUnavailable
		}
		seen[digest] = true
	}
	digest, err := contracts.Digest(records)
	// Confirm durability before acknowledging a record after an uncertain
	// response. The guard namespace itself is separately inode-bound.
	if err != nil || pin != digest || syncDirectory(g.closures) != nil {
		return closedLaunches{}, spend.ErrUnavailable
	}
	return records, nil
}

func (g *guard) rejectClosedBeforeApproval(uid uint32, ref contracts.LaunchRef) error {
	records, err := g.loadClosedLaunches(uid)
	if err != nil {
		return err
	}
	digest, err := contracts.Digest(ref)
	if err != nil {
		return spend.ErrUnavailable
	}
	if slices.Contains(records.LaunchSHA256s, digest) {
		return ErrRevoked
	}
	return nil
}

func (g *guard) recordUnfundedClosure(uid uint32, ref contracts.LaunchRef) error {
	records, err := g.loadClosedLaunches(uid)
	if err != nil {
		return err
	}
	digest, err := contracts.Digest(ref)
	if err != nil {
		return spend.ErrUnavailable
	}
	if slices.Contains(records.LaunchSHA256s, digest) {
		return nil
	}
	if len(records.LaunchSHA256s) >= maxUnfundedClosures {
		return spend.ErrExhausted
	}
	records.LaunchSHA256s = append(records.LaunchSHA256s, digest)
	raw, err := encodeState(records)
	if err != nil || len(raw) > maxClosureBytes {
		return spend.ErrUnavailable
	}
	key := closureUIDKey(uid)
	state := g.state
	if _, indexed := state.ClosedLaunchesByUID[key]; !indexed && len(state.ClosedLaunchesByUID) >= maxClosureUIDs {
		return spend.ErrExhausted
	}
	state.ClosedLaunchesByUID = maps.Clone(state.ClosedLaunchesByUID)
	state.ClosedLaunchesByUID[key] = contracts.SHA256(raw)
	// Advance the pin first. If publication is interrupted after this point
	// this controller's new approvals and spending stay unavailable.
	if err := publish(g.root, guardName, state, false); err != nil {
		return err
	}
	return publishStateBytes(g.closures, key+".json", raw, false)
}
