package providerconfig

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

type ReleasePublication struct {
	SchemaVersion int                             `json:"schema_version"`
	Purpose       string                          `json:"purpose"`
	Scope         contracts.Scope                 `json:"scope"`
	Settings      string                          `json:"settings_revision"`
	Cutoff        time.Time                       `json:"window_cutoff"`
	Selection     string                          `json:"selection_sha256"`
	Publisher     string                          `json:"publisher"`
	Tag           string                          `json:"tag"`
	NotesSHA256   string                          `json:"notes_sha256"`
	Build         github.VerifiedCandidateArchive `json:"build"`
}

type ReleasePublicationPlan struct {
	Publication ReleasePublication `json:"publication"`
	Message     string             `json:"message_base64"`
}

type ReleasePublicationApproval struct {
	Publication ReleasePublication `json:"publication"`
	Signature   string             `json:"signature"`
}

type PublicationApprovalReceipt struct {
	ReleasePublicationApproval
	RecordedAt time.Time `json:"recorded_at,omitzero"`
}

var previewTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)$`)

func ValidPreviewTag(tag string) bool {
	if len(tag) > 96 {
		return false
	}
	parts := previewTag.FindStringSubmatch(tag)
	if parts == nil {
		return false
	}
	for id := range strings.SplitSeq(parts[4], ".") {
		if len(id) > 1 && id[0] == '0' && !strings.ContainsFunc(id, func(r rune) bool { return r < '0' || r > '9' }) {
			return false
		}
	}
	return true
}

// PlanReleasePublication binds a verified build to one repository release
// window and the exact bytes of the proposed release notes.
func PlanReleasePublication(path string, scope contracts.Scope, revision, tag, notes string,
	build github.VerifiedCandidateArchive, now time.Time,
) (out ReleasePublicationPlan, err error) {
	root, err := openRoot(path)
	if err != nil {
		return out, err
	}
	defer root.Close()
	snapshot, err := load(root)
	if err != nil {
		return out, err
	}
	proposal, _, policy, err := candidateSelectionTarget(root, snapshot, scope, revision, now)
	if err != nil {
		return out, err
	}
	receipt, err := readCandidateSelection(root, policy, proposal)
	if err != nil {
		return out, err
	}
	return publicationPlan(policy, receipt, tag, notes, build)
}

func publicationPlan(policy ReleasePolicy, receipt *CandidateSelectionReceipt, tag, notes string,
	build github.VerifiedCandidateArchive,
) (out ReleasePublicationPlan, err error) {
	if policy.ReleasePublisher == nil {
		return out, ErrDenied
	}
	if receipt == nil || receipt.RecordedAt.IsZero() {
		return out, ErrConflict
	}
	p := receipt.Selection.Proposal
	if !ValidPreviewTag(tag) || !contracts.IsDigest(notes) || build.SchemaVersion != contracts.Version ||
		!build.Repository.Same(p.Repository) || build.Revision != p.Revision || policy.Branch != "main" ||
		build.RunID == 0 || build.Attempt == 0 || build.ArtifactID == 0 ||
		!contracts.IsDigest(build.ArchiveSHA256) || !contracts.IsDigest(build.SBOMSHA256) {
		return out, ErrInvalid
	}
	selected, err := contracts.Digest(receipt)
	if err != nil {
		return out, err
	}
	// The operator's --repo spelling may differ from the saved pin in case
	// only. Sign and retain the saved spelling so later readbacks agree.
	build.Repository = p.Repository
	publication := ReleasePublication{SchemaVersion: contracts.Version, Purpose: "nwaf-authorize-preview-publication",
		Scope: p.Scope, Settings: p.Settings, Cutoff: p.Window.Cutoff, Selection: selected,
		Publisher: policy.ReleasePublisher.Principal, Tag: tag, NotesSHA256: notes, Build: build}
	raw, err := json.Marshal(publication)
	return ReleasePublicationPlan{Publication: publication, Message: base64.StdEncoding.EncodeToString(raw)}, err
}

func validatePublicationApproval(approval ReleasePublicationApproval, policy ReleasePolicy, receipt *CandidateSelectionReceipt) error {
	p := approval.Publication
	current, err := publicationPlan(policy, receipt, p.Tag, p.NotesSHA256, p.Build)
	if err != nil {
		return err
	}
	if current.Publication != p {
		return ErrConflict
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(current.Message)
	if err != nil || !verifyReleaseSignature(*policy.ReleasePublisher, raw, approval.Signature) {
		return ErrDenied
	}
	return nil
}

// RecordPublicationApproval preserves the first signed preview authorization
// under the same lock as settings changes and candidate selection.
func RecordPublicationApproval(ctx context.Context, path string, approval ReleasePublicationApproval, now func() time.Time) error {
	root, err := openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return err
	}
	defer lock.Close()
	settings, err := load(root)
	if err != nil {
		return err
	}
	p := approval.Publication
	recordedAt := now().UTC()
	selected, _, policy, err := candidateSelectionTarget(root, settings, p.Scope, p.Settings, recordedAt)
	if err != nil {
		return err
	}
	receipt, err := readCandidateSelection(root, policy, selected)
	if err != nil {
		return err
	}
	if err := validatePublicationApproval(approval, policy, receipt); err != nil {
		return err
	}
	name, err := publicationApprovalName(selected)
	if err != nil {
		return err
	}
	previous, err := readPublicationApproval(root, name, policy, receipt)
	if err != nil {
		return err
	}
	if previous != nil {
		if previous.ReleasePublicationApproval == approval {
			return nil
		}
		return ErrConflict
	}
	if recordedAt.Before(receipt.RecordedAt) {
		return ErrConflict
	}
	data, err := json.Marshal(PublicationApprovalReceipt{ReleasePublicationApproval: approval, RecordedAt: recordedAt})
	if err != nil {
		return err
	}
	return writePrivate(ctx, root, name, data)
}

func publicationApprovalName(p ScheduledProposal) (string, error) {
	name, err := buildReservationName(p.Repository.ID, p.Window.Cutoff)
	return strings.Replace(name, "release-build-", "release-publication-", 1), err
}

func ReadPublicationApproval(path string, settings Snapshot, proposal ScheduledProposal) (*PublicationApprovalReceipt, error) {
	if settings.Revision != proposal.Settings {
		return nil, ErrConflict
	}
	policy, err := settings.ReleasePolicy(proposal.Scope)
	if err != nil || policy.ReleasePublisher == nil {
		return nil, nil
	}
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return publicationApprovalFor(root, policy, proposal)
}

func ReadCurrentPublicationApproval(path string, scope contracts.Scope, revision string, now time.Time) (*PublicationApprovalReceipt, error) {
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	settings, err := load(root)
	if err != nil {
		return nil, err
	}
	proposal, _, policy, err := candidateSelectionTarget(root, settings, scope, revision, now)
	if err != nil {
		return nil, err
	}
	if policy.ReleasePublisher == nil {
		return nil, ErrDenied
	}
	return publicationApprovalFor(root, policy, proposal)
}

// ObserveApprovedPublication rechecks the current approval after public
// readback. An earlier policy or window cannot report a current publication.
func ObserveApprovedPublication(ctx context.Context, path string, scope contracts.Scope, revision string) (github.PublicReleaseObservation, error) {
	return observeApprovedPublication(ctx, path, scope, revision, time.Now, github.ObservePublicRelease)
}

func observeApprovedPublication(ctx context.Context, path string, scope contracts.Scope, revision string, now func() time.Time,
	observe func(context.Context, github.PublicReleaseTarget) (github.PublicReleaseObservation, error),
) (out github.PublicReleaseObservation, err error) {
	approval, err := ReadCurrentPublicationApproval(path, scope, revision, now())
	if err != nil {
		return out, err
	}
	if approval == nil || approval.RecordedAt.IsZero() {
		return out, ErrDenied
	}
	p := approval.Publication
	out, err = observe(ctx, github.PublicReleaseTarget{Build: p.Build, Tag: p.Tag, NotesSHA256: p.NotesSHA256,
		ApprovedAt: approval.RecordedAt})
	if err != nil {
		return out, err
	}
	current, err := ReadCurrentPublicationApproval(path, scope, revision, now())
	if err != nil || current == nil || *current != *approval {
		return github.PublicReleaseObservation{}, ErrConflict
	}
	return out, nil
}

func publicationApprovalFor(root *os.Root, policy ReleasePolicy, proposal ScheduledProposal) (*PublicationApprovalReceipt, error) {
	receipt, err := readCandidateSelection(root, policy, proposal)
	if err != nil {
		return nil, err
	}
	name, err := publicationApprovalName(proposal)
	if err != nil {
		return nil, err
	}
	return readPublicationApproval(root, name, policy, receipt)
}

func readPublicationApproval(root *os.Root, name string, policy ReleasePolicy, receipt *CandidateSelectionReceipt) (*PublicationApprovalReceipt, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if !privateFile(file) {
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	var approval PublicationApprovalReceipt
	if err != nil || jsoninput.DecodeBounded(raw, &approval, maxBytes) != nil ||
		validatePublicationApproval(approval.ReleasePublicationApproval, policy, receipt) != nil ||
		(!approval.RecordedAt.IsZero() && approval.RecordedAt.Before(receipt.RecordedAt)) {
		return nil, ErrInvalid
	}
	return &approval, nil
}
