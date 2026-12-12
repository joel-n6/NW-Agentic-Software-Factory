package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

type previewDraftReservation struct {
	Plan       github.PreviewDraftPlan `json:"plan"`
	ReservedAt time.Time               `json:"reserved_at"`
	ReleaseID  uint64                  `json:"release_id,string,omitempty"`
}

// PreviewDraftReservation reads or consumes an exact approval under the
// settings lock. A numeric GitHub repository and tag allow one attempt.
func PreviewDraftReservation(ctx context.Context, path string, plan github.PreviewDraftPlan, acquire bool,
	now func() time.Time,
) (time.Time, bool, error) {
	return updatePreviewDraftReservation(ctx, path, plan, acquire, 0, now)
}

func RetainStagedPreviewDraft(ctx context.Context, path string, plan github.PreviewDraftPlan, releaseID uint64, now func() time.Time) error {
	if releaseID == 0 {
		return ErrInvalid
	}
	_, _, err := updatePreviewDraftReservation(ctx, path, plan, false, releaseID, now)
	return err
}

func updatePreviewDraftReservation(ctx context.Context, path string, plan github.PreviewDraftPlan, acquire bool, releaseID uint64,
	now func() time.Time,
) (time.Time, bool, error) {
	var zero time.Time
	if plan.Validate() != nil || !ValidPreviewTag(plan.Tag) {
		return zero, false, ErrInvalid
	}
	root, err := openRoot(path)
	if err != nil {
		return zero, false, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return zero, false, err
	}
	defer lock.Close()
	clock := now().UTC()
	name, _, previous, err := checkedPreviewDraft(root, plan, clock)
	if err != nil {
		return zero, false, err
	}
	if previous != nil {
		if releaseID != 0 && previous.ReleaseID != releaseID {
			if previous.ReleaseID != 0 {
				return zero, false, ErrConflict
			}
			previous.ReleaseID = releaseID
			raw, err := json.Marshal(previous)
			if err != nil {
				return zero, false, err
			}
			if err := writePrivate(ctx, root, name, raw); err != nil {
				return zero, false, err
			}
		}
		return previous.ReservedAt, false, nil
	}
	if releaseID != 0 {
		return zero, false, ErrConflict
	}
	if !acquire {
		return zero, false, nil
	}
	raw, err := json.Marshal(previewDraftReservation{Plan: plan, ReservedAt: clock})
	if err != nil {
		return zero, false, err
	}
	if err := writePrivate(ctx, root, name, raw); err != nil {
		return zero, false, err
	}
	return clock, true, nil
}

func checkedPreviewDraft(root *os.Root, plan github.PreviewDraftPlan, clock time.Time) (
	string, *PublicationApprovalReceipt, *previewDraftReservation, error,
) {
	settings, err := load(root)
	if err != nil {
		return "", nil, nil, err
	}
	proposal, _, policy, err := candidateSelectionTarget(root, settings, plan.Scope, plan.Settings, clock)
	if err != nil {
		return "", nil, nil, err
	}
	receipt, err := publicationApprovalFor(root, policy, proposal)
	if err != nil {
		return "", nil, nil, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() || receipt.RecordedAt.After(clock) {
		return "", nil, nil, ErrConflict
	}
	digest, err := contracts.Digest(receipt)
	if err != nil {
		return "", nil, nil, err
	}
	p := receipt.Publication
	if digest != plan.Approval || p.Tag != plan.Tag || p.NotesSHA256 != plan.NotesSHA256 ||
		p.Build.Repository != plan.Repository || p.Build.Revision != plan.Revision {
		return "", nil, nil, ErrConflict
	}
	name, err := previewDraftName(plan.Repository.ID, plan.Tag)
	if err != nil {
		return "", nil, nil, err
	}
	previous, err := readPreviewDraftReservation(root, name)
	if err != nil {
		return "", nil, nil, err
	}
	if previous != nil && (previous.Plan != plan || previous.ReservedAt.Before(receipt.RecordedAt) || previous.ReservedAt.After(clock)) {
		return "", nil, nil, ErrConflict
	}
	return name, receipt, previous, nil
}

func previewDraftName(repository uint64, tag string) (string, error) {
	key, err := contracts.Digest(struct {
		Repository uint64 `json:"repository_id,string"`
		Tag        string `json:"tag"`
	}{repository, tag})
	return "release-draft-" + key + ".json", err
}

func readPreviewDraftReservation(root *os.Root, name string) (*previewDraftReservation, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !privateFile(f) {
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var saved previewDraftReservation
	if err != nil || jsoninput.DecodeBounded(raw, &saved, maxBytes) != nil || saved.ReservedAt.IsZero() {
		return nil, ErrInvalid
	}
	return &saved, nil
}
