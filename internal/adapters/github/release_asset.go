package github

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const releaseUploadOrigin = "https://uploads.github.com"

type PreviewAssetPlan struct {
	Draft     PreviewDraftPlan `json:"draft"`
	ReleaseID uint64           `json:"release_id,string"`
	Name      string           `json:"name"`
	SHA256    string           `json:"sha256"`
}

func (p PreviewAssetPlan) Validate() error {
	if p.Draft.Validate() != nil || p.ReleaseID == 0 || !contracts.IsDigest(p.SHA256) || previewAssetLimit(p.Name) == 0 {
		return contracts.Reject(contracts.CodeInvalid, "supply one approved asset and the exact staged release")
	}
	return nil
}

type PreviewAssetObservation struct {
	State     string                 `json:"state"`
	Reason    string                 `json:"reason,omitempty"`
	ReleaseID uint64                 `json:"release_id,string"`
	Name      string                 `json:"name"`
	Asset     *PublishedReleaseAsset `json:"asset,omitempty"`
	App       *AppScopeObservation   `json:"app_scope,omitempty"`
}

type previewAssetRecord struct {
	ID        uint64     `json:"id"`
	Name      string     `json:"name"`
	State     string     `json:"state"`
	Size      int64      `json:"size"`
	Digest    string     `json:"digest"`
	Uploader  appAccount `json:"uploader"`
	CreatedAt time.Time  `json:"created_at"`
}

func previewAssetLimit(name string) int64 {
	switch name {
	case candidateArchive:
		return maxCandidateArchive
	case candidateArchive + ".sha256":
		return 512
	case candidateArchive + ".spdx.json":
		return maxCandidateSPDX
	default:
		return 0
	}
}

func openPreviewAsset(ctx context.Context, plan PreviewAssetPlan, directory string) (file *os.File, size int64, closeFile func(), err error) {
	if err := plan.Validate(); err != nil {
		return nil, 0, nil, err
	}
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return nil, 0, nil, contracts.Reject(contracts.CodeInvalid, "supply an absolute candidate download directory")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, 0, nil, err
	}
	defer root.Close()
	private, err := os.MkdirTemp("", "factory-preview-asset-")
	if err != nil {
		return nil, 0, nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(private)
		}
	}()
	filePath := filepath.Join(private, plan.Name)
	digest, size, err := snapshotCandidateFile(ctx, root, plan.Name, filePath, previewAssetLimit(plan.Name))
	if err != nil {
		return nil, 0, nil, err
	}
	if digest != plan.SHA256 {
		return nil, 0, nil, contracts.Reject(contracts.CodeConflict, "local file differs from the signed asset digest")
	}
	file, err = os.Open(filePath)
	if err != nil {
		return nil, 0, nil, err
	}
	return file, size, func() {
		file.Close()
		os.RemoveAll(private)
	}, nil
}

func CheckPreviewAsset(ctx context.Context, plan PreviewAssetPlan, directory string) error {
	_, _, cleanup, err := openPreviewAsset(ctx, plan, directory)
	if err == nil {
		cleanup()
	}
	return err
}

// UploadPreviewAsset sends the checked snapshot to the fixed GitHub upload
// origin. A prior reservation changes the operation into readback only.
func UploadPreviewAsset(ctx context.Context, plan PreviewAssetPlan, directory string, stagedAt time.Time, jwt io.Reader,
	reservation func(ctx context.Context, acquire bool) (time.Time, bool, error),
) (PreviewAssetObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return uploadPreviewAsset(ctx, plan, directory, stagedAt, jwt, reservation, client, apiOrigin, releaseUploadOrigin, time.Now)
}

func uploadPreviewAsset(ctx context.Context, plan PreviewAssetPlan, directory string, stagedAt time.Time, jwt io.Reader,
	reservation func(context.Context, bool) (time.Time, bool, error), client *http.Client, origin, uploadOrigin string,
	now func() time.Time,
) (out PreviewAssetObservation, err error) {
	if stagedAt.IsZero() || stagedAt.After(now()) || reservation == nil {
		return out, contracts.Reject(contracts.CodeInvalid, "a staged draft and durable asset reservation are required")
	}
	file, size, cleanup, err := openPreviewAsset(ctx, plan, directory)
	if err != nil {
		return out, err
	}
	defer cleanup()
	out = PreviewAssetObservation{State: "unconfirmed", ReleaseID: plan.ReleaseID, Name: plan.Name}
	const uploadWindow = 3 * time.Minute
	ctx, cancel := context.WithTimeout(ctx, uploadWindow)
	defer cancel()
	draft := plan.Draft
	root := "/repos/" + draft.Repository.Owner + "/" + draft.Repository.Name
	path := root + "/releases/" + strconv.FormatUint(plan.ReleaseID, 10)
	p := &probe{client: client, origin: origin}
	target := Target{Scope: draft.Scope, Owner: draft.Repository.Owner, Repository: draft.Repository.Name,
		RepositoryID: draft.Repository.ID, HeadRepositoryID: draft.Repository.ID, HeadSHA: draft.Revision,
		Deadline: now().Add(uploadWindow)}
	app, err := withVerifiedRepositoryApp(ctx, target, draft.Installation, "release-asset", "contents", jwt,
		client, origin, apiVersion, now, draft.BotID, func(ctx context.Context, api *appScopeHTTP, token string, expires time.Time) error {
			checkDraft := func() string {
				var remote previewDraft
				if _, _, why := api.request(ctx, http.MethodGet, path, token, "", http.StatusOK, &remote); why != "" {
					return why
				}
				if remote.ID != plan.ReleaseID || !matchesPreviewDraft(draft, remote, stagedAt, now()) {
					return "asset_target_not_exact_staged_draft"
				}
				_, why := readReleaseTag(ctx, p, root, draft.Tag, draft.Revision)
				return why
			}
			if why := checkDraft(); why != "" {
				out.Reason = why
				return nil
			}
			at, _, err := reservation(ctx, false)
			if err != nil {
				return err
			}
			existing, why := findPreviewAsset(ctx, api, path, token, plan.Name)
			switch {
			case why != "":
				out.Reason = why
				return nil
			case existing != nil:
				if why := checkDraft(); why != "" {
					out.Reason = why
					return nil
				}
				confirmPreviewAsset(&out, plan, *existing, at, now(), size, 0)
				return nil
			case !at.IsZero():
				out.Reason = "prior_asset_upload_unconfirmed"
				return nil
			}
			if why := checkDraft(); why != "" {
				out.Reason = why
				return nil
			}
			if !now().Before(expires) || ctx.Err() != nil {
				out.Reason = "upload_window_ended"
				return nil
			}
			at, fresh, err := reservation(ctx, true)
			if err != nil {
				return err
			}
			if !fresh || at.IsZero() {
				out.Reason = "prior_asset_upload_unconfirmed"
				return nil
			}
			var ack previewAssetRecord
			uploadPath := path + "/assets?name=" + url.QueryEscape(plan.Name)
			_, _, why = api.requestBody(ctx, http.MethodPost, uploadOrigin, uploadPath, token,
				"application/octet-stream", io.LimitReader(file, size), size, http.StatusCreated, &ack)
			if why != "" {
				out.Reason = "asset_upload_outcome_unknown"
				return nil
			}
			if why := checkDraft(); why != "" {
				out.Reason = why
				return nil
			}
			stored, why := findPreviewAsset(ctx, api, path, token, plan.Name)
			if why != "" || stored == nil || ack.ID == 0 {
				out.Reason = "asset_upload_outcome_unknown"
				return nil
			}
			confirmPreviewAsset(&out, plan, *stored, at, now(), size, ack.ID)
			return nil
		})
	out.App = &app
	if app.State != "verified" {
		out.State, out.Reason, out.Asset = "unconfirmed", app.Reason, nil
	}
	return out, err
}

func findPreviewAsset(ctx context.Context, api *appScopeHTTP, path, token, name string) (*previewAssetRecord, string) {
	var assets []previewAssetRecord
	header, _, why := api.request(ctx, http.MethodGet, path+"/assets?per_page=4", token, "", http.StatusOK, &assets)
	if why != "" {
		return nil, why
	}
	if assets == nil || len(assets) > 3 || header.Get("Link") != "" {
		return nil, "draft_asset_inventory_unconfirmed"
	}
	var found *previewAssetRecord
	seen := make(map[string]bool, len(assets))
	for _, asset := range assets {
		if previewAssetLimit(asset.Name) == 0 {
			return nil, "draft_has_unapproved_asset_name"
		}
		if seen[asset.Name] {
			return nil, "draft_asset_name_not_unique"
		}
		seen[asset.Name] = true
		if asset.Name == name {
			found = &asset
		}
	}
	return found, ""
}

func confirmPreviewAsset(out *PreviewAssetObservation, plan PreviewAssetPlan, asset previewAssetRecord, reserved, now time.Time,
	size int64, acknowledged uint64,
) {
	if reserved.IsZero() || asset.ID == 0 || (acknowledged != 0 && asset.ID != acknowledged) ||
		asset.Name != plan.Name || asset.State != "uploaded" || asset.Size != size || asset.Digest != "sha256:"+plan.SHA256 ||
		asset.Uploader.ID != plan.Draft.BotID || asset.Uploader.Type != "Bot" || asset.CreatedAt.IsZero() ||
		asset.CreatedAt.Before(reserved.Truncate(time.Second)) || asset.CreatedAt.After(now) {
		out.Reason = "asset_not_attributed_to_this_reservation"
		return
	}
	out.State, out.Asset = "asset_observed", &PublishedReleaseAsset{ID: asset.ID, Name: plan.Name, SHA256: plan.SHA256}
}
