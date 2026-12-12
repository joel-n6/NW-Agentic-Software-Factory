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

// PlanPreviewPromotion resolves the owner's current signed selection and
// upload receipts in one settings snapshot.
func PlanPreviewPromotion(ctx context.Context, path string, scope contracts.Scope, revision string, releaseID uint64,
	now func() time.Time,
) (github.PreviewPromotionPlan, error) {
	var out github.PreviewPromotionPlan
	if scope.Validate() != nil || !contracts.IsDigest(revision) || releaseID == 0 {
		return out, ErrInvalid
	}
	root, err := openRoot(path)
	if err != nil {
		return out, err
	}
	defer root.Close()
	lock, err := lockSettings(ctx, root)
	if err != nil {
		return out, err
	}
	defer lock.Close()
	return checkedPreviewPromotion(root, scope, revision, releaseID, now().UTC())
}

func checkedPreviewPromotion(root *os.Root, scope contracts.Scope, revision string, releaseID uint64, at time.Time) (
	out github.PreviewPromotionPlan, err error,
) {
	settings, err := load(root)
	if err != nil {
		return out, err
	}
	proposal, _, policy, err := candidateSelectionTarget(root, settings, scope, revision, at)
	if err != nil {
		return out, err
	}
	receipt, err := publicationApprovalFor(root, policy, proposal)
	if err != nil {
		return out, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() || receipt.RecordedAt.After(at) {
		return out, ErrConflict
	}
	publication := receipt.Publication
	name, err := previewDraftName(publication.Build.Repository.ID, publication.Tag)
	if err != nil {
		return out, err
	}
	draft, err := readPreviewDraftReservation(root, name)
	if err != nil {
		return out, err
	}
	if draft == nil || draft.ReleaseID != releaseID || draft.Plan.Scope != scope || draft.Plan.Settings != revision {
		return out, ErrConflict
	}
	_, current, checked, err := checkedPreviewDraft(root, draft.Plan, at)
	if err != nil {
		return out, err
	}
	if checked == nil || *checked != *draft || *current != *receipt {
		return out, ErrConflict
	}
	plan := github.PreviewPromotionPlan{Draft: draft.Plan, ReleaseID: releaseID, Build: publication.Build,
		ApprovedAt: receipt.RecordedAt, StagedAt: draft.ReservedAt}
	for i, role := range [...]string{"archive", "checksum", "sbom"} {
		asset, err := github.PreviewAsset(publication.Build, role)
		if err != nil {
			return out, err
		}
		assetPlan := github.PreviewAssetPlan{Draft: draft.Plan, ReleaseID: releaseID, Name: asset.Name, SHA256: asset.SHA256}
		name, err := previewAssetReservationName(assetPlan)
		if err != nil {
			return out, err
		}
		record, err := readPreviewAssetReservation(root, name)
		if err != nil {
			return out, err
		}
		if record == nil || record.Plan != assetPlan || record.AssetID == 0 || record.ReservedAt.After(at) {
			return out, ErrConflict
		}
		asset.ID = record.AssetID
		plan.Assets[i] = github.PreviewPromotionAsset{PublishedReleaseAsset: asset, ReservedAt: record.ReservedAt}
	}
	if err := plan.Validate(); err != nil {
		return out, ErrConflict
	}
	return plan, nil
}

type previewPromotionReservation struct {
	PlanSHA256 string    `json:"plan_sha256"`
	ReservedAt time.Time `json:"reserved_at"`
}

// PreviewPromotionReservation is a one-attempt journal for a repository and
// release ID. The exact plan and its signed evidence are recomputed under lock.
func PreviewPromotionReservation(ctx context.Context, path string, plan github.PreviewPromotionPlan, acquire bool,
	now func() time.Time,
) (time.Time, bool, error) {
	var zero time.Time
	if plan.Validate() != nil {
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
	at := now().UTC()
	current, err := checkedPreviewPromotion(root, plan.Draft.Scope, plan.Draft.Settings, plan.ReleaseID, at)
	if err != nil {
		return zero, false, err
	}
	if current != plan {
		return zero, false, ErrConflict
	}
	digest, err := contracts.Digest(plan)
	if err != nil {
		return zero, false, err
	}
	key, err := contracts.Digest(struct {
		Repository uint64 `json:"repository_id,string"`
		ReleaseID  uint64 `json:"release_id,string"`
	}{plan.Draft.Repository.ID, plan.ReleaseID})
	if err != nil {
		return zero, false, err
	}
	name := "release-promote-" + key + ".json"
	previous, err := readPreviewPromotionReservation(root, name)
	if err != nil {
		return zero, false, err
	}
	if previous != nil {
		if previous.PlanSHA256 != digest || previous.ReservedAt.Before(plan.StagedAt) || previous.ReservedAt.After(at) {
			return zero, false, ErrConflict
		}
		return previous.ReservedAt, false, nil
	}
	if !acquire {
		return zero, false, nil
	}
	raw, err := json.Marshal(previewPromotionReservation{PlanSHA256: digest, ReservedAt: at})
	if err != nil {
		return zero, false, err
	}
	if err := writePrivate(ctx, root, name, raw); err != nil {
		return zero, false, err
	}
	return at, true, nil
}

func readPreviewPromotionReservation(root *os.Root, name string) (*previewPromotionReservation, error) {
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
	var saved previewPromotionReservation
	if err != nil || jsoninput.DecodeBounded(raw, &saved, maxBytes) != nil || saved.ReservedAt.IsZero() ||
		!contracts.IsDigest(saved.PlanSHA256) {
		return nil, ErrInvalid
	}
	return &saved, nil
}
