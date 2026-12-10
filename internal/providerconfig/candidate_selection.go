package providerconfig

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

// CandidateSelection identifies one scheduled build source and the two checks
// observed for its original PR head. It carries no publication authority.
type CandidateSelection struct {
	SchemaVersion int               `json:"schema_version"`
	Purpose       string            `json:"purpose"`
	Proposal      ScheduledProposal `json:"proposal"`
	Principal     string            `json:"principal"`
	CodeCheck     uint64            `json:"code_check_id,string"`
	SecurityCheck uint64            `json:"security_check_id,string"`
}

type CandidateSelectionPlan struct {
	Selection CandidateSelection `json:"selection"`
	Message   string             `json:"message_base64"`
}

type SignedCandidateSelection struct {
	Selection CandidateSelection `json:"selection"`
	Signature string             `json:"signature"`
}

type CandidateSelectionReceipt struct {
	SignedCandidateSelection
	RecordedAt time.Time `json:"recorded_at,omitzero"`
}

// ReadCurrentCandidateSelection checks the selection against the active
// revision and release window using one settings snapshot.
func ReadCurrentCandidateSelection(path string, scope contracts.Scope, revision string, now time.Time) (*CandidateSelectionReceipt, error) {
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
	return readCandidateSelection(root, policy, proposal)
}

func CandidateSelectionTarget(path string, scope contracts.Scope, revision string, now time.Time) (
	ScheduledProposal, contracts.MergedReviewTarget, ReleasePolicy, error,
) {
	root, err := openRoot(path)
	if err != nil {
		return ScheduledProposal{}, contracts.MergedReviewTarget{}, ReleasePolicy{}, err
	}
	defer root.Close()
	settings, err := load(root)
	if err != nil {
		return ScheduledProposal{}, contracts.MergedReviewTarget{}, ReleasePolicy{}, err
	}
	return candidateSelectionTarget(root, settings, scope, revision, now)
}

func candidateSelectionTarget(root *os.Root, settings Snapshot, scope contracts.Scope, revision string, now time.Time) (
	ScheduledProposal, contracts.MergedReviewTarget, ReleasePolicy, error,
) {
	proposal, target, err := releaseReviewTarget(root, settings, scope, revision, now)
	if err != nil {
		return proposal, target, ReleasePolicy{}, err
	}
	policy, err := settings.ReleasePolicy(scope)
	if err != nil || policy.CandidateSelector == nil {
		return proposal, target, ReleasePolicy{}, ErrDenied
	}
	return proposal, target, policy, nil
}

func PlanCandidateSelection(proposal ScheduledProposal, principal string, code, security uint64) (CandidateSelectionPlan, error) {
	selection := CandidateSelection{
		SchemaVersion: contracts.Version, Purpose: "nwaf-scheduled-release-candidate-selection",
		Proposal: proposal, Principal: principal, CodeCheck: code, SecurityCheck: security,
	}
	if !proposal.valid() || !contracts.IsSlug(principal) || code == 0 || security == 0 || code == security {
		return CandidateSelectionPlan{}, ErrInvalid
	}
	raw, err := json.Marshal(selection)
	return CandidateSelectionPlan{Selection: selection, Message: base64.StdEncoding.EncodeToString(raw)}, err
}

func verifyCandidateSelection(record SignedCandidateSelection, policy ReleasePolicy, proposal ScheduledProposal) error {
	if policy.CandidateSelector == nil {
		return ErrDenied
	}
	plan, err := PlanCandidateSelection(proposal, policy.CandidateSelector.Principal,
		record.Selection.CodeCheck, record.Selection.SecurityCheck)
	if err != nil || record.Selection != plan.Selection {
		return ErrDenied
	}
	raw, msgErr := base64.StdEncoding.Strict().DecodeString(plan.Message)
	if msgErr != nil || !verifyReleaseSignature(*policy.CandidateSelector, raw, record.Signature) {
		return ErrDenied
	}
	return nil
}

// RecordCandidateSelection rechecks the retained proposal, the active window
// and the signer under the settings lock. Replays preserve the first record.
func RecordCandidateSelection(ctx context.Context, path string, record SignedCandidateSelection, now func() time.Time) error {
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
	p := record.Selection.Proposal
	recordedAt := now().UTC()
	proposal, _, policy, err := candidateSelectionTarget(root, settings, p.Scope, p.Settings, recordedAt)
	if err != nil {
		return err
	}
	if err := verifyCandidateSelection(record, policy, proposal); err != nil {
		return err
	}
	previous, err := readCandidateSelection(root, policy, proposal)
	if err != nil {
		return err
	}
	if previous != nil {
		if previous.SignedCandidateSelection == record {
			return nil
		}
		return ErrConflict
	}
	name, err := candidateSelectionName(proposal)
	if err != nil {
		return err
	}
	if recordedAt.Before(proposal.ObservedAt) {
		return ErrConflict
	}
	raw, err := json.Marshal(CandidateSelectionReceipt{SignedCandidateSelection: record, RecordedAt: recordedAt})
	if err != nil {
		return err
	}
	return writePrivate(ctx, root, name, raw)
}

func ReadCandidateSelection(path string, settings Snapshot, proposal ScheduledProposal) (*CandidateSelectionReceipt, error) {
	if settings.Revision != proposal.Settings {
		return nil, ErrConflict
	}
	policy, err := settings.ReleasePolicy(proposal.Scope)
	if err != nil || policy.CandidateSelector == nil {
		return nil, nil
	}
	root, err := openRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readCandidateSelection(root, policy, proposal)
}

func candidateSelectionName(p ScheduledProposal) (string, error) {
	name, err := proposalName(p.Scope, p.Window.Cutoff)
	return strings.Replace(name, "release-proposal-", "release-selection-", 1), err
}

func readCandidateSelection(root *os.Root, policy ReleasePolicy, p ScheduledProposal) (*CandidateSelectionReceipt, error) {
	name, err := candidateSelectionName(p)
	if err != nil {
		return nil, err
	}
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
	var record CandidateSelectionReceipt
	if err != nil || jsoninput.DecodeBounded(raw, &record, maxBytes) != nil ||
		verifyCandidateSelection(record.SignedCandidateSelection, policy, p) != nil ||
		(!record.RecordedAt.IsZero() && record.RecordedAt.Before(p.ObservedAt)) {
		return nil, ErrInvalid
	}
	return &record, nil
}
