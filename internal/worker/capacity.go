package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const (
	capacityDir  = ".capacity"
	capacityFile = "limits.json"
	capacityLock = ".admission.lock"
)

// CapacityLimits enroll an operator-owned worker journal as one local pool.
// Every participating worker on this host must use this journal.
type CapacityLimits struct {
	SchemaVersion int               `json:"schema_version"`
	Host          int               `json:"host"`
	Projects      []ProjectCapacity `json:"projects"`
}

type ProjectCapacity struct {
	ProjectID string `json:"project_id"`
	Limit     int    `json:"limit"`
}

func (p CapacityLimits) validate() error {
	if p.SchemaVersion != contracts.Version || p.Host < 1 || len(p.Projects) == 0 {
		return contracts.Reject(contracts.CodeInvalid, "capacity requires version 1, a positive host limit and enrolled projects")
	}
	seen := make(map[string]bool, len(p.Projects))
	for _, project := range p.Projects {
		scope := contracts.Scope{ProjectID: project.ProjectID, RepositoryID: "fixture", SourceID: "fixture"}
		if scope.Validate() != nil || project.Limit < 1 || project.Limit > p.Host || seen[project.ProjectID] {
			return contracts.Reject(contracts.CodeInvalid, "each capacity project needs a valid ID and a positive limit within the host limit")
		}
		seen[project.ProjectID] = true
	}
	return nil
}

// Digest is the stable operator pin for these limits, independent of the
// ordering of projects in the reviewed input file.
func (p CapacityLimits) Digest() (string, error) {
	p, err := p.canonical()
	if err != nil {
		return "", err
	}
	return contracts.Digest(p)
}

func (p CapacityLimits) canonical() (CapacityLimits, error) {
	if err := p.validate(); err != nil {
		return CapacityLimits{}, err
	}
	p.Projects = slices.Clone(p.Projects)
	slices.SortFunc(p.Projects, func(a, b ProjectCapacity) int { return strings.Compare(a.ProjectID, b.ProjectID) })
	if raw, err := json.Marshal(p); err != nil || len(raw)+1 > jsoninput.MaxBytes {
		return CapacityLimits{}, contracts.WithCause(contracts.CodeInvalid, "capacity enrollment exceeds the worker journal input limit", err)
	}
	return p, nil
}

// EnrollCapacity durably selects immutable limits for this journal. A partial
// reservation remains visible so a Start cannot mistake it for a legacy root.
func EnrollCapacity(ctx context.Context, path string, limits CapacityLimits) error {
	limits, err := limits.canonical()
	if err != nil {
		return err
	}
	root, err := openJournalRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockJournal(ctx, root, capacityLock)
	if err != nil {
		return err
	}
	defer lock.Close()
	existing, err := readLimits(root)
	if err != nil {
		return err
	}
	if existing != nil {
		if existing.Host != limits.Host || !slices.Equal(existing.Projects, limits.Projects) {
			return contracts.Reject(contracts.CodeConflict, "worker journal already has different capacity limits")
		}
		return nil
	}
	if err := root.Mkdir(capacityDir, 0o700); err != nil {
		return journalError("cannot reserve capacity enrollment", err)
	}
	if err := syncDir(root); err != nil {
		return journalError("cannot sync capacity enrollment reservation", err)
	}
	dir, err := openPrivateChild(root, capacityDir)
	if err != nil {
		return journalError("cannot open capacity enrollment", err)
	}
	defer dir.Close()
	if err := writeExclusive(dir, capacityFile, limits); err != nil {
		return journalError("cannot durably enroll capacity limits", err)
	}
	return nil
}

func readLimits(root *os.Root) (*CapacityLimits, error) {
	if _, err := root.Lstat(capacityDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, journalError("capacity enrollment cannot be verified", err)
	}
	dir, err := openPrivateChild(root, capacityDir)
	if err != nil {
		return nil, journalError("capacity enrollment is inaccessible; reconcile before admitting another launch", err)
	}
	defer dir.Close()
	var limits CapacityLimits
	if err := readFile(dir, capacityFile, &limits); err != nil {
		return nil, journalError("capacity enrollment is incomplete or invalid; reconcile before admitting another launch", err)
	}
	if err := limits.validate(); err != nil {
		return nil, journalError("capacity enrollment is invalid; reconcile before admitting another launch", err)
	}
	if !slices.IsSortedFunc(limits.Projects, func(a, b ProjectCapacity) int { return strings.Compare(a.ProjectID, b.ProjectID) }) {
		return nil, journalError("capacity enrollment project order is invalid; reconcile before admitting another launch", nil)
	}
	return &limits, nil
}

func openPrivateChild(root *os.Root, key string) (*os.Root, error) {
	info, err := root.Lstat(key)
	if err != nil {
		return nil, err
	}
	if !privateDirectory(info) {
		return nil, errors.New("journal directory must be private")
	}
	dir, err := root.OpenRoot(key)
	if err != nil {
		// Lstat already discovered the reservation. A concurrent fault must not
		// be treated as an unenrolled root.
		return nil, journalError("journal directory changed while opening", err)
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		dir.Close()
		return nil, errors.New("journal directory changed while opening")
	}
	return dir, nil
}

// reserveStart serializes only fresh admissions. Retries release the admission
// lock before acquiring their step lock, which may be held during backend I/O.
func (s Service) reserveStart(ctx context.Context, in contracts.LaunchInvocation, receipt contracts.LaunchReceipt) (*journal, error) {
	root, err := openJournalRoot(s.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lock, err := lockJournal(ctx, root, capacityLock)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	ref := in.Request.Ref
	key, err := stepKey(ref)
	if err != nil {
		return nil, err
	}
	if _, err := root.Lstat(key); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, journalError("cannot inspect existing launch reservation", err)
		}
		_ = lock.Close()
		return openStep(ctx, root, ref, journalWrite)
	}
	limits, err := readLimits(root)
	if err != nil {
		return nil, err
	}
	if err := verifyCapacityPin(s.CapacitySHA256, limits); err != nil {
		return nil, err
	}
	if limits != nil {
		if err := checkCapacity(ctx, root, *limits, ref.Scope.ProjectID); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, journalError("admission ended before reserving a work slot", err)
	}
	if !s.clock().Before(in.Request.Deadline) {
		return nil, contracts.Reject(contracts.CodeExpired, "launch deadline passed before admission")
	}
	if in.Request.Provider != nil && s.GuardReservation == nil {
		return nil, contracts.Reject(contracts.CodeConflict, "provider selection requires controller admission")
	}
	var j *journal
	reserve := func() error {
		opened, err := openStep(ctx, root, ref, journalCreate)
		if err != nil {
			return err
		}
		if opened.fresh {
			if err := opened.initialize(in, receipt); err != nil {
				opened.close()
				return err
			}
		}
		j = opened
		return nil
	}
	if s.GuardReservation != nil {
		err = s.GuardReservation(ctx, in.Request, reserve)
	} else {
		err = reserve()
	}
	if err != nil {
		if j != nil {
			j.close()
		}
		return nil, err
	}
	if j == nil {
		return nil, contracts.Reject(contracts.CodeConflict, "controller did not reserve the launch")
	}
	return j, nil
}

// ValidateCapacitySelection confirms the configured managed worker has not
// omitted an already enrolled pool. Admission rechecks the pin under its lock.
func ValidateCapacitySelection(path, pin string) error {
	root, err := openJournalRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	limits, err := readLimits(root)
	if err != nil {
		return err
	}
	if limits != nil && pin == "" {
		return contracts.Reject(contracts.CodeConflict, "managed worker must pin the enrolled capacity pool")
	}
	return verifyCapacityPin(pin, limits)
}

func verifyCapacityPin(pin string, limits *CapacityLimits) error {
	if pin == "" {
		return nil
	}
	if !contracts.IsDigest(pin) {
		return contracts.Reject(contracts.CodeInvalid, "managed capacity requires a valid SHA-256 pin")
	}
	if limits == nil {
		return contracts.Reject(contracts.CodeUnknown, "managed capacity enrollment is missing; reconcile the journal before starting new work")
	}
	// readLimits already verified the stored limits and canonical ordering.
	digest, err := contracts.Digest(limits)
	if err != nil {
		return journalError("cannot verify persisted capacity enrollment identity", err)
	}
	if digest != pin {
		return contracts.Reject(contracts.CodeConflict, "managed capacity enrollment does not match the configured digest")
	}
	return nil
}

type capacityCount struct {
	occupied, unconfirmed int
}

func (c *capacityCount) add(confirmed bool) {
	c.occupied++
	if !confirmed {
		c.unconfirmed++
	}
}

func (c capacityCount) check(limit int, dimension string) error {
	if c.occupied < limit {
		return nil
	}
	if c.occupied-c.unconfirmed < limit {
		return contracts.Reject(contracts.CodeUnknown, dimension+" capacity is held by unconfirmed launches")
	}
	return contracts.Reject(contracts.CodeCapacity, dimension+" worker capacity is full")
}

func checkCapacity(ctx context.Context, root *os.Root, limits CapacityLimits, project string) error {
	idx, found := slices.BinarySearchFunc(limits.Projects, project, func(entry ProjectCapacity, id string) int {
		return strings.Compare(entry.ProjectID, id)
	})
	if !found {
		return contracts.Reject(contracts.CodeInvalid, "launch project is not enrolled in this capacity pool")
	}
	entries, err := root.Open(".")
	if err != nil {
		return journalError("cannot list capacity reservations", err)
	}
	defer entries.Close()
	var host, scoped capacityCount
	for {
		keys, err := entries.Readdirnames(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return journalError("cannot enumerate capacity reservations", err)
		}
		for _, key := range keys {
			if err := ctx.Err(); err != nil {
				return journalError("capacity scan ended without a complete count", err)
			}
			if key == capacityDir || key == capacityLock {
				continue
			}
			id, occupied, confirmed := occupiedReservation(root, key)
			if !occupied {
				continue
			}
			host.add(confirmed)
			// If lineage is missing entirely, ownership may be this project.
			if id == "" || id == project {
				scoped.add(confirmed)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if err := host.check(limits.Host, "host"); err != nil {
		return err
	}
	return scoped.check(limits.Projects[idx].Limit, "project")
}

// An occupied receipt can become terminal concurrently, which only decreases
// capacity usage. If its atomic rename is visible, sync the directory before
// crediting the slot, closing the rename-to-fsync crash window.
func occupiedReservation(root *os.Root, key string) (project string, occupied, confirmed bool) {
	if !contracts.IsDigest(key) {
		return "", true, false
	}
	dir, err := openPrivateChild(root, key)
	if err != nil {
		return "", true, false
	}
	defer dir.Close()
	proof, err := readNoDispatch(dir, key)
	if err == nil {
		info, statErr := root.Stat(".")
		if statErr != nil {
			return "", true, false
		}
		id, idErr := journalID(root.Name(), info)
		if idErr != nil || id != proof.JournalID {
			return "", true, false
		}
		return proof.Ref.Scope.ProjectID, false, true
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", true, false
	}
	in, err := readIntent(dir)
	if err != nil {
		return "", true, false
	}
	derived, err := stepKey(in.Request.Ref)
	if err != nil || derived != key {
		return "", true, false
	}
	project = in.Request.Ref.Scope.ProjectID
	var r contracts.LaunchReceipt
	if err := readFile(dir, receiptFile, &r); err != nil || verifyReceipt(in, r) != nil {
		return project, true, false
	}
	if r.LeaseOccupied {
		return project, true, r.State == contracts.LaunchRunning && r.Observation != nil && r.Observation.State == contracts.LaunchRunning
	}
	if err := syncDir(dir); err != nil {
		return project, true, false
	}
	return project, false, true
}
