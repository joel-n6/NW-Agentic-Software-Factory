package github

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// PreviewPromotionPlan pins the reviewed draft and every uploaded asset before
// the operator can approve a public release.
type PreviewPromotionPlan struct {
	Draft      PreviewDraftPlan         `json:"draft"`
	ReleaseID  uint64                   `json:"release_id,string"`
	Build      VerifiedCandidateArchive `json:"build"`
	ApprovedAt time.Time                `json:"approved_at"`
	StagedAt   time.Time                `json:"staged_at"`
	Assets     [3]PreviewPromotionAsset `json:"assets"`
}

type PreviewPromotionAsset struct {
	PublishedReleaseAsset
	ReservedAt time.Time `json:"reserved_at"`
}

func (p PreviewPromotionPlan) Validate() error {
	invalid := func() error {
		return contracts.Reject(contracts.CodeInvalid, "promotion requires an exact approved draft and three retained asset identities")
	}
	if p.Draft.Validate() != nil || p.ReleaseID == 0 || p.Build.SchemaVersion != contracts.Version ||
		p.Build.Repository != p.Draft.Repository || p.Build.Revision != p.Draft.Revision ||
		!contracts.IsDigest(p.Build.ArchiveSHA256) || !contracts.IsDigest(p.Build.SBOMSHA256) ||
		p.ApprovedAt.IsZero() || p.StagedAt.Before(p.ApprovedAt) {
		return invalid()
	}
	for i, expected := range approvedReleaseAssets(p.Build) {
		got := p.Assets[i]
		if got.ID == 0 || got.Name != expected.Name || got.SHA256 != expected.SHA256 || got.ReservedAt.Before(p.StagedAt) {
			return invalid()
		}
		for _, previous := range p.Assets[:i] {
			if previous.ID == got.ID {
				return invalid()
			}
		}
	}
	return nil
}

type PreviewPromotionObservation struct {
	State       string                    `json:"state"`
	Reason      string                    `json:"reason,omitempty"`
	Publication *PublicReleaseObservation `json:"publication,omitempty"`
	App         *AppScopeObservation      `json:"app_scope,omitempty"`
}

// PromotePreview uses one attended publication attempt for an exact draft.
// GitHub does not offer an atomic precondition on draft and asset metadata.
// The operator must control all edits to the draft, tag, and assets during the
// command. A prior attempt can only be reconciled with public readback.
func PromotePreview(ctx context.Context, plan PreviewPromotionPlan, jwt io.Reader,
	reservation func(context.Context, bool) (time.Time, bool, error),
) (PreviewPromotionObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return promotePreview(ctx, plan, jwt, reservation, client, apiOrigin, time.Now)
}

func promotePreview(ctx context.Context, plan PreviewPromotionPlan, jwt io.Reader,
	reservation func(context.Context, bool) (time.Time, bool, error), client *http.Client, origin string, now func() time.Time,
) (out PreviewPromotionObservation, err error) {
	if plan.Validate() != nil || reservation == nil || plan.StagedAt.After(now()) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the exact approved promotion and its durable reservation")
	}
	for _, asset := range plan.Assets {
		if asset.ReservedAt.After(now()) {
			return out, contracts.Reject(contracts.CodeInvalid, "promotion contains an upload reservation dated in the future")
		}
	}
	const window = 50 * time.Second
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	out.State = "unconfirmed"
	at, _, err := reservation(ctx, false)
	if err != nil {
		return out, err
	}
	draft := plan.Draft
	p := &probe{client: client, origin: origin}
	if !at.IsZero() {
		return readPromotedPreview(ctx, p, plan, at, out, now)
	}
	root := "/repos/" + draft.Repository.Owner + "/" + draft.Repository.Name
	path := root + "/releases/" + strconv.FormatUint(plan.ReleaseID, 10)
	target := Target{Scope: draft.Scope, Owner: draft.Repository.Owner, Repository: draft.Repository.Name,
		RepositoryID: draft.Repository.ID, HeadRepositoryID: draft.Repository.ID, HeadSHA: draft.Revision, Deadline: now().Add(window)}
	app, err := withVerifiedRepositoryApp(ctx, target, draft.Installation, "release-promote", "contents", jwt,
		client, origin, apiVersion, now, draft.BotID, func(ctx context.Context, api *appScopeHTTP, token string, expires time.Time) error {
			if why := verifyPromotionDraft(ctx, p, api, root, path, token, plan, now()); why != "" {
				out.Reason = why
				return nil
			}
			reserved, fresh, err := reservation(ctx, true)
			if err != nil {
				return err
			}
			at = reserved
			if !fresh || at.IsZero() {
				return nil
			}
			if why := verifyPromotionDraft(ctx, p, api, root, path, token, plan, now()); why != "" {
				out.Reason = why
				return nil
			}
			if ctx.Err() != nil || !now().Before(expires) {
				out.Reason = "publication_window_ended"
				return nil
			}
			var acknowledgement publicRelease
			const publish = `{"draft":false,"prerelease":true,"make_latest":"false"}`
			if _, _, why := api.request(ctx, http.MethodPatch, path, token, publish, http.StatusOK, &acknowledgement); why != "" ||
				acknowledgement.ID != plan.ReleaseID {
				out.Reason = "publication_response_unconfirmed"
			}
			return nil
		})
	out.App = &app
	if err != nil {
		return out, err
	}
	if app.State != "verified" {
		out.Reason = app.Reason
	}
	if at.IsZero() {
		return out, nil
	}
	return readPromotedPreview(ctx, p, plan, at, out, now)
}

func verifyPromotionDraft(ctx context.Context, p *probe, api *appScopeHTTP, root, path, token string,
	plan PreviewPromotionPlan, at time.Time,
) string {
	var assets []previewAssetRecord
	header, _, why := api.request(ctx, http.MethodGet, path+"/assets?per_page=4", token, "", http.StatusOK, &assets)
	if why != "" {
		return why
	}
	if len(assets) != len(plan.Assets) || header.Get("Link") != "" {
		return "draft_asset_set_differs"
	}
	for _, expected := range plan.Assets {
		matched := false
		for _, asset := range assets {
			if asset.ID == expected.ID && asset.Name == expected.Name && asset.State == "uploaded" &&
				asset.Size > 0 && asset.Size <= previewAssetLimit(expected.Name) && asset.Digest == "sha256:"+expected.SHA256 &&
				asset.Uploader.ID == plan.Draft.BotID && asset.Uploader.Type == "Bot" && !asset.CreatedAt.IsZero() &&
				!asset.CreatedAt.Before(expected.ReservedAt.Truncate(time.Second)) && !asset.CreatedAt.After(at) {
				matched = true
				break
			}
		}
		if !matched {
			return "draft_asset_identity_changed"
		}
	}
	var draft previewDraft
	if _, _, why := api.request(ctx, http.MethodGet, path, token, "", http.StatusOK, &draft); why != "" {
		return why
	}
	if draft.ID != plan.ReleaseID || !matchesPreviewDraft(plan.Draft, draft, plan.StagedAt, at) {
		return "publication_target_not_exact_staged_draft"
	}
	_, why = readReleaseTag(ctx, p, root, plan.Draft.Tag, plan.Draft.Revision)
	return why
}

func readPromotedPreview(ctx context.Context, p *probe, plan PreviewPromotionPlan, at time.Time,
	out PreviewPromotionObservation, now func() time.Time,
) (PreviewPromotionObservation, error) {
	observed, err := observePublicRelease(ctx, p, PublicReleaseTarget{Build: plan.Build, Tag: plan.Draft.Tag,
		NotesSHA256: plan.Draft.NotesSHA256, ApprovedAt: plan.ApprovedAt}, now)
	if err != nil {
		return out, err
	}
	if observed.State != "publication_observed" {
		if out.Reason == "" {
			out.Reason = observed.Reason
		}
		return out, nil
	}
	if observed.ReleaseID != plan.ReleaseID || observed.PublishedAt.Before(at.Truncate(time.Second)) ||
		len(observed.Assets) != len(plan.Assets) {
		out.Reason = "public_release_differs_from_reserved_promotion"
		return out, nil
	}
	for i, asset := range observed.Assets {
		if asset != plan.Assets[i].PublishedReleaseAsset {
			out.Reason = "public_assets_differ_from_reserved_promotion"
			return out, nil
		}
	}
	out.State, out.Reason, out.Publication = "publication_observed", "", &observed
	return out, nil
}
