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

type previewAssetReservation struct {
	Plan       github.PreviewAssetPlan `json:"plan"`
	ReservedAt time.Time               `json:"reserved_at"`
	AssetID    uint64                  `json:"asset_id,string,omitempty"`
}

func PlanPreviewAsset(path string, scope contracts.Scope, revision, role string, releaseID uint64, now time.Time) (
	out github.PreviewAssetPlan, stagedAt time.Time, err error,
) {
	receipt, err := ReadCurrentPublicationApproval(path, scope, revision, now)
	if err != nil {
		return out, stagedAt, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() {
		return out, stagedAt, ErrDenied
	}
	publication := receipt.Publication
	asset, err := github.PreviewAsset(publication.Build, role)
	if err != nil {
		return out, stagedAt, err
	}
	root, err := openRoot(path)
	if err != nil {
		return out, stagedAt, err
	}
	defer root.Close()
	name, err := previewDraftName(publication.Build.Repository.ID, publication.Tag)
	if err != nil {
		return out, stagedAt, err
	}
	observed, err := readPreviewDraftReservation(root, name)
	if err != nil {
		return out, stagedAt, err
	}
	if observed == nil || observed.ReleaseID == 0 || observed.ReleaseID != releaseID ||
		observed.Plan.Scope != scope || observed.Plan.Settings != revision {
		return out, stagedAt, ErrConflict
	}
	_, current, stage, err := checkedPreviewDraft(root, observed.Plan, now)
	if err != nil {
		return out, stagedAt, err
	}
	if stage == nil || *stage != *observed || *current != *receipt {
		return out, stagedAt, ErrConflict
	}
	return github.PreviewAssetPlan{Draft: stage.Plan, ReleaseID: releaseID, Name: asset.Name, SHA256: asset.SHA256}, stage.ReservedAt, nil
}

// PreviewAssetReservation independently rechecks the signed asset and
// confirmed draft before reserving an upload to their exact repository.
func PreviewAssetReservation(ctx context.Context, path string, plan github.PreviewAssetPlan, acquire bool,
	now func() time.Time,
) (time.Time, bool, error) {
	return updatePreviewAssetReservation(ctx, path, plan, acquire, 0, now)
}

// RetainPreviewAsset pins the ID reported by the verified upload readback to
// the original reservation. A later readback cannot replace that identity.
func RetainPreviewAsset(ctx context.Context, path string, plan github.PreviewAssetPlan, observed github.PreviewAssetObservation,
	now func() time.Time,
) error {
	asset := observed.Asset
	if observed.State != "asset_observed" || observed.ReleaseID != plan.ReleaseID || observed.Name != plan.Name ||
		asset == nil || asset.ID == 0 || asset.Name != plan.Name || asset.SHA256 != plan.SHA256 ||
		observed.App == nil || observed.App.State != "verified" {
		return ErrInvalid
	}
	_, _, err := updatePreviewAssetReservation(ctx, path, plan, false, asset.ID, now)
	return err
}

func updatePreviewAssetReservation(ctx context.Context, path string, plan github.PreviewAssetPlan, acquire bool,
	assetID uint64, now func() time.Time,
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
	_, approval, draft, err := checkedPreviewDraft(root, plan.Draft, at)
	if err != nil {
		return zero, false, err
	}
	if draft == nil || draft.ReleaseID != plan.ReleaseID || !allowedPreviewAsset(approval.Publication.Build, plan) {
		return zero, false, ErrConflict
	}
	name, err := previewAssetReservationName(plan)
	if err != nil {
		return zero, false, err
	}
	previous, err := readPreviewAssetReservation(root, name)
	if err != nil {
		return zero, false, err
	}
	if previous != nil {
		if previous.Plan != plan || previous.ReservedAt.Before(draft.ReservedAt) || previous.ReservedAt.After(at) {
			return zero, false, ErrConflict
		}
		if assetID != 0 && previous.AssetID != assetID {
			if previous.AssetID != 0 {
				return zero, false, ErrConflict
			}
			previous.AssetID = assetID
			if err := writePreviewAssetReservation(ctx, root, name, *previous); err != nil {
				return zero, false, err
			}
		}
		return previous.ReservedAt, false, nil
	}
	if assetID != 0 {
		return zero, false, ErrConflict
	}
	if !acquire {
		return zero, false, nil
	}
	if err := writePreviewAssetReservation(ctx, root, name, previewAssetReservation{Plan: plan, ReservedAt: at}); err != nil {
		return zero, false, err
	}
	return at, true, nil
}

func writePreviewAssetReservation(ctx context.Context, root *os.Root, name string, record previewAssetReservation) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writePrivate(ctx, root, name, raw)
}

func previewAssetReservationName(plan github.PreviewAssetPlan) (string, error) {
	key, err := contracts.Digest(struct {
		Repository uint64 `json:"repository_id,string"`
		ReleaseID  uint64 `json:"release_id,string"`
		Name       string `json:"name"`
	}{plan.Draft.Repository.ID, plan.ReleaseID, plan.Name})
	if err != nil {
		return "", err
	}
	return "release-asset-" + key + ".json", nil
}

func allowedPreviewAsset(build github.VerifiedCandidateArchive, plan github.PreviewAssetPlan) bool {
	for _, role := range []string{"archive", "checksum", "sbom"} {
		asset, _ := github.PreviewAsset(build, role)
		if asset.Name == plan.Name && asset.SHA256 == plan.SHA256 {
			return true
		}
	}
	return false
}

func readPreviewAssetReservation(root *os.Root, name string) (*previewAssetReservation, error) {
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
	var saved previewAssetReservation
	if err != nil || jsoninput.DecodeBounded(raw, &saved, maxBytes) != nil || saved.ReservedAt.IsZero() {
		return nil, ErrInvalid
	}
	return &saved, nil
}
