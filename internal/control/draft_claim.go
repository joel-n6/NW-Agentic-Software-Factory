package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

const (
	draftJournalName = "draft-publication.json"
	draftWitnessName = "draft-publication.sha256"
	maxDraftAttempts = 64
)

type draftJournal struct {
	SchemaVersion  int            `json:"schema_version"`
	InstallationID string         `json:"installation_id"`
	Attempts       []draftAttempt `json:"attempts"`
}

var draftBranchPart = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)

type draftAttempt struct {
	RepositoryID     uint64 `json:"repository_id,string"`
	BaseBranch       string `json:"base_branch"`
	HeadBranch       string `json:"head_branch"`
	EnrollmentSHA256 string `json:"enrollment_sha256"`
	ApprovalSHA256   string `json:"approval_sha256"`
}

type draftAttemptKey struct {
	RepositoryID uint64
	HeadBranch   string
}

func (d draftAttempt) key() draftAttemptKey {
	return draftAttemptKey{d.RepositoryID, d.HeadBranch}
}

func (d draftAttempt) valid() bool {
	return d.RepositoryID != 0 && d.BaseBranch == "main" && validDraftBranch(d.HeadBranch) &&
		contracts.IsDigest(d.ApprovalSHA256) && contracts.IsDigest(d.EnrollmentSHA256)
}

func validDraftBranch(branch string) bool {
	suffix, ok := strings.CutPrefix(branch, "factory-fixture/")
	if !ok || len(branch) > 256 || strings.Contains(suffix, "..") || strings.HasSuffix(branch, ".") {
		return false
	}
	for part := range strings.SplitSeq(suffix, "/") {
		if !draftBranchPart.MatchString(part) || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func validDraftAttempts(attempts []draftAttempt) bool {
	if attempts == nil || len(attempts) > maxDraftAttempts {
		return false
	}
	seen := make(map[draftAttemptKey]bool, len(attempts))
	for _, attempt := range attempts {
		if !attempt.valid() || seen[attempt.key()] {
			return false
		}
		seen[attempt.key()] = true
	}
	return true
}

// DraftReserved checks exact publication and installed ownership before the
// caller reads signing credentials. An existing attempt can be reconciled.
func (i *Installation) DraftReserved(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) (bool, error) {
	return i.draftReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, false)
}

// ReserveDraft records the publication attempt before the network request.
// The repository and head branch remain reserved even if dispatch fails or
// later readback cannot determine whether GitHub created the draft.
func (i *Installation) ReserveDraft(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) error {
	_, err := i.draftReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, true)
	return err
}

func (i *Installation) draftReservation(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string, reserve bool) (bool, error) {
	if i == nil || i.ID == "" {
		return false, unavailableOwnership()
	}
	if err := e.Validate(time.Now().UTC()); err != nil {
		return false, err
	}
	owner, err := i.measureOwner(ctx, e, namespaceID)
	if err != nil {
		return false, err
	}
	attempt := draftAttempt{RepositoryID: repositoryID, BaseBranch: baseBranch, HeadBranch: headBranch,
		EnrollmentSHA256: owner.EnrollmentDigest, ApprovalSHA256: approvalSHA256}
	if !attempt.valid() {
		return false, contracts.Reject(contracts.CodeInvalid, "draft reservation requires the exact fixture repository, branches and approval")
	}

	var found bool
	err = i.withRegistry(ctx, func(root *os.Root, _ *os.File, state ownershipRegistry) error {
		owned, err := state.matchesOwner(owner)
		if err != nil {
			return err
		}
		if !owned {
			return unavailableOwnership()
		}
		journal, witness, err := loadDraftJournal(root, i.ID)
		if err != nil {
			return err
		}
		defer witness.Close()
		for _, prior := range journal.Attempts {
			if prior.key() != attempt.key() {
				continue
			}
			if !reserve && prior == attempt {
				found = true
				return nil
			}
			return contracts.Reject(contracts.CodeConflict, "draft publication was already reserved for this repository and branch; reconcile the original attempt")
		}
		if len(journal.Attempts) >= maxDraftAttempts {
			return contracts.Reject(contracts.CodeCapacity, "single-host installation supports at most 64 draft attempts")
		}
		if !reserve {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.Validate(time.Now().UTC()); err != nil {
			return err
		}
		journal.Attempts = append(journal.Attempts, attempt)
		return saveDraftJournal(root, witness, journal)
	})
	return found, err
}

func unavailableDraftJournal() error {
	return contracts.Reject(contracts.CodeMissingLineage, "draft publication journal or witness is unavailable; use the original installation and reconcile before dispatch")
}

// Initialize only while creating an installation from an empty root. Opening
// an existing installation cannot distinguish older code from lost evidence.
func initializeDraftJournal(root *os.Root, installationID string) error {
	witness, err := root.OpenFile(draftWitnessName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return unavailableDraftJournal()
	}
	journal := draftJournal{SchemaVersion: contracts.Version, InstallationID: installationID, Attempts: []draftAttempt{}}
	return errors.Join(saveDraftJournal(root, witness, journal), witness.Close())
}

func saveDraftJournal(root *os.Root, witness *os.File, journal draftJournal) error {
	data, err := json.Marshal(journal)
	if err != nil || len(data) > jsoninput.MaxBytes {
		return unavailableDraftJournal()
	}
	if err := saveWitnessedFile(root, witness, draftJournalName, ".draft-publication-", data); err != nil {
		return unavailableDraftJournal()
	}
	return nil
}

func loadDraftJournal(root *os.Root, installationID string) (draftJournal, *os.File, error) {
	var journal draftJournal
	state, err := openDraftJournalFile(root, draftJournalName, os.O_RDONLY)
	if err != nil {
		return journal, nil, err
	}
	defer state.Close()
	data, err := io.ReadAll(io.LimitReader(state, jsoninput.MaxBytes+1))
	if err != nil || jsoninput.Decode(data, &journal) != nil || journal.SchemaVersion != contracts.Version ||
		journal.InstallationID != installationID || !validDraftAttempts(journal.Attempts) {
		return draftJournal{}, nil, unavailableDraftJournal()
	}

	witness, err := openDraftJournalFile(root, draftWitnessName, os.O_RDWR)
	if err != nil {
		return draftJournal{}, nil, err
	}
	pin, err := io.ReadAll(io.LimitReader(witness, sha256.Size*2+1))
	if err != nil || string(pin) != contracts.SHA256(data) {
		witness.Close()
		return draftJournal{}, nil, unavailableDraftJournal()
	}
	return journal, witness, nil
}

func openDraftJournalFile(root *os.Root, name string, flags int) (*os.File, error) {
	file, err := root.OpenFile(name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, unavailableDraftJournal()
	}
	info, err := file.Stat()
	observed, observedErr := root.Lstat(name)
	if err != nil || observedErr != nil || !info.Mode().IsRegular() || !ownedMode(info, 0o600) ||
		!os.SameFile(info, observed) {
		file.Close()
		return nil, unavailableDraftJournal()
	}
	return file, nil
}
