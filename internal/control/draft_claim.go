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
	draftJournalName             = "draft-publication.json"
	draftWitnessName             = "draft-publication.sha256"
	maxPublicationAttempts       = 64
	draftOnlyJournalVersion      = 1
	branchAndDraftJournalVersion = 2
)

type draftJournal struct {
	SchemaVersion  int                  `json:"schema_version"`
	InstallationID string               `json:"installation_id"`
	DraftAttempts  []publicationAttempt `json:"attempts"`
	BranchAttempts []publicationAttempt `json:"branch_attempts,omitempty"`
}

type publicationEffect string

const (
	draftEffect  publicationEffect = "draft"
	branchEffect publicationEffect = "branch"
)

// Never rewrite a draft-only journal merely because a new binary opened it.
// Once it contains a branch attempt, an older reader must refuse publication.
func (j draftJournal) valid() bool {
	if !validPublicationAttempts(j.DraftAttempts) {
		return false
	}
	switch j.SchemaVersion {
	case draftOnlyJournalVersion:
		return j.BranchAttempts == nil
	case branchAndDraftJournalVersion:
		if len(j.BranchAttempts) == 0 || !validPublicationAttempts(j.BranchAttempts) {
			return false
		}
		for _, draft := range j.DraftAttempts {
			branch, exists := findPublicationAttempt(j.BranchAttempts, draft.key())
			if exists && branch.EnrollmentSHA256 != draft.EnrollmentSHA256 {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (j *draftJournal) attempts(effect publicationEffect) *[]publicationAttempt {
	if effect == branchEffect {
		return &j.BranchAttempts
	}
	return &j.DraftAttempts
}

var draftBranchPart = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)

type publicationAttempt struct {
	RepositoryID     uint64 `json:"repository_id,string"`
	BaseBranch       string `json:"base_branch"`
	HeadBranch       string `json:"head_branch"`
	EnrollmentSHA256 string `json:"enrollment_sha256"`
	ApprovalSHA256   string `json:"approval_sha256"`
}

type publicationAttemptKey struct {
	RepositoryID uint64
	HeadBranch   string
}

func (d publicationAttempt) key() publicationAttemptKey {
	return publicationAttemptKey{d.RepositoryID, d.HeadBranch}
}

func (d publicationAttempt) valid() bool {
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

func validPublicationAttempts(attempts []publicationAttempt) bool {
	if attempts == nil || len(attempts) > maxPublicationAttempts {
		return false
	}
	seen := make(map[publicationAttemptKey]bool, len(attempts))
	for _, attempt := range attempts {
		if !attempt.valid() || seen[attempt.key()] {
			return false
		}
		seen[attempt.key()] = true
	}
	return true
}

func findPublicationAttempt(attempts []publicationAttempt, key publicationAttemptKey) (publicationAttempt, bool) {
	for _, attempt := range attempts {
		if attempt.key() == key {
			return attempt, true
		}
	}
	return publicationAttempt{}, false
}

// BranchReserved checks the exact branch publication binding without
// preparing a new write. An existing attempt can be reconciled.
func (i *Installation) BranchReserved(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) (bool, error) {
	return i.publicationReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, branchEffect, false)
}

// ReserveBranch records a single branch creation attempt before dispatch.
// An ambiguous or failed outcome retains the original reservation.
func (i *Installation) ReserveBranch(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) error {
	_, err := i.publicationReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, branchEffect, true)
	return err
}

// DraftReserved checks exact publication and installed ownership before the
// caller reads signing credentials. An existing attempt can be reconciled.
func (i *Installation) DraftReserved(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) (bool, error) {
	return i.publicationReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, draftEffect, false)
}

// ReserveDraft records the publication attempt before the network request.
// The repository and head branch remain reserved even if dispatch fails or
// later readback cannot determine whether GitHub created the draft.
func (i *Installation) ReserveDraft(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string) error {
	_, err := i.publicationReservation(ctx, e, namespaceID, repositoryID, baseBranch, headBranch, approvalSHA256, draftEffect, true)
	return err
}

func (i *Installation) publicationReservation(ctx context.Context, e contracts.Enrollment, namespaceID string,
	repositoryID uint64, baseBranch, headBranch, approvalSHA256 string, effect publicationEffect, reserve bool) (bool, error) {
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
	attempt := publicationAttempt{RepositoryID: repositoryID, BaseBranch: baseBranch, HeadBranch: headBranch,
		EnrollmentSHA256: owner.EnrollmentDigest, ApprovalSHA256: approvalSHA256}
	if !attempt.valid() {
		return false, contracts.Reject(contracts.CodeInvalid, "publication reservation requires the exact fixture repository, branches and approval")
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
		attempts := journal.attempts(effect)
		if prior, exists := findPublicationAttempt(*attempts, attempt.key()); exists {
			if !reserve && prior == attempt {
				found = true
				return nil
			}
			return contracts.Reject(contracts.CodeConflict, string(effect)+" publication was already reserved for this repository and branch; reconcile the original attempt")
		}
		if err := journal.checkOtherEffect(effect, attempt); err != nil {
			return err
		}
		if len(*attempts) >= maxPublicationAttempts {
			return contracts.Reject(contracts.CodeCapacity, "single-host installation supports at most 64 attempts for "+string(effect)+" publication")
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
		*attempts = append(*attempts, attempt)
		if effect == branchEffect {
			journal.SchemaVersion = branchAndDraftJournalVersion
		}
		return saveDraftJournal(root, witness, journal)
	})
	return found, err
}

func (j draftJournal) checkOtherEffect(effect publicationEffect, attempt publicationAttempt) error {
	if effect == branchEffect {
		if _, exists := findPublicationAttempt(j.DraftAttempts, attempt.key()); exists {
			return contracts.Reject(contracts.CodeConflict, "an earlier draft used this branch; reconcile the original draft")
		}
	} else if branch, exists := findPublicationAttempt(j.BranchAttempts, attempt.key()); exists &&
		branch.EnrollmentSHA256 != attempt.EnrollmentSHA256 {
		return contracts.Reject(contracts.CodeConflict, "the branch reservation belongs to a different installed enrollment")
	}
	return nil
}

func unavailableDraftJournal() error {
	return contracts.Reject(contracts.CodeMissingLineage, "publication journal or witness is unavailable; use the original installation and reconcile before dispatch")
}

// Initialize only while creating an installation from an empty root. Opening
// an existing installation cannot distinguish older code from lost evidence.
func initializeDraftJournal(root *os.Root, installationID string) error {
	witness, err := root.OpenFile(draftWitnessName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return unavailableDraftJournal()
	}
	journal := draftJournal{SchemaVersion: draftOnlyJournalVersion, InstallationID: installationID, DraftAttempts: []publicationAttempt{}}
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
	if err != nil || jsoninput.Decode(data, &journal) != nil || journal.InstallationID != installationID || !journal.valid() {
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

// CheckStagedBranch checks the local publication journal without reserving a
// write. An operator-staged branch must have no factory push reservation.
func (i *Installation) CheckStagedBranch(ctx context.Context, e contracts.Enrollment, namespaceID string, repositoryID uint64, head, pushDigest string) error {
	if i == nil || i.ID == "" {
		return unavailableOwnership()
	}
	if err := e.Validate(time.Now().UTC()); err != nil {
		return err
	}
	if repositoryID == 0 || !validDraftBranch(head) || (pushDigest != "" && !contracts.IsDigest(pushDigest)) {
		return contracts.Reject(contracts.CodeInvalid, "invalid staged branch identity")
	}
	owner, err := i.measureOwner(ctx, e, namespaceID)
	if err != nil {
		return err
	}
	return i.withRegistry(ctx, func(root *os.Root, _ *os.File, state ownershipRegistry) error {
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
		key := publicationAttemptKey{repositoryID, head}
		if _, found := findPublicationAttempt(journal.DraftAttempts, key); found {
			return contracts.Reject(contracts.CodeConflict, "draft already reserved; reconcile the original draft")
		}
		push, found := findPublicationAttempt(journal.BranchAttempts, key)
		if found != (pushDigest != "") || found && (push.EnrollmentSHA256 != owner.EnrollmentDigest || push.ApprovalSHA256 != pushDigest) {
			return contracts.Reject(contracts.CodeConflict, "staged branch does not match the installed push record; reconcile the original branch")
		}
		return ctx.Err()
	})
}
