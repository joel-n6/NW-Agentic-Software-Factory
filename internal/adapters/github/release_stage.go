package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type PreviewDraftPlan struct {
	SchemaVersion int                              `json:"schema_version"`
	Scope         contracts.Scope                  `json:"scope"`
	Settings      string                           `json:"settings_revision"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Revision      string                           `json:"revision"`
	Tag           string                           `json:"tag"`
	NotesSHA256   string                           `json:"notes_sha256"`
	Approval      string                           `json:"approval_sha256"`
	Installation  AppInstallationTarget            `json:"installation"`
	BotID         uint64                           `json:"bot_id,string"`
}

func (p PreviewDraftPlan) Validate() error {
	if p.SchemaVersion != contracts.Version || p.Scope.Validate() != nil || p.Repository.Validate() != nil ||
		!revision.MatchString(p.Revision) || !releaseTag.MatchString(p.Tag) || !strings.Contains(p.Tag, "-") ||
		strings.Contains(p.Tag, "..") || strings.HasSuffix(p.Tag, ".lock") || !contracts.IsDigest(p.NotesSHA256) ||
		!contracts.IsDigest(p.Settings) || !contracts.IsDigest(p.Approval) || p.BotID == 0 ||
		p.Installation.SchemaVersion != contracts.Version || p.Installation.AppID == 0 ||
		p.Installation.InstallationID == 0 || p.Installation.AccountID == 0 {
		return contracts.Reject(contracts.CodeInvalid, "draft staging requires the pinned preview, approval, installation and bot")
	}
	return nil
}

type PreviewDraftObservation struct {
	State     string               `json:"state"`
	Reason    string               `json:"reason,omitempty"`
	Tag       string               `json:"tag"`
	ReleaseID uint64               `json:"release_id,string,omitempty"`
	App       *AppScopeObservation `json:"app_scope,omitempty"`
}

type previewDraft struct {
	publicRelease
	Name      string     `json:"name"`
	Author    appAccount `json:"author"`
	CreatedAt time.Time  `json:"created_at"`
}

// StagePreviewDraft sends at most one draft creation request. The durable
// reservation callback returns the original reservation time and whether
// this call created it. An existing reservation only permits readback.
func StagePreviewDraft(ctx context.Context, plan PreviewDraftPlan, notes []byte, jwt io.Reader,
	reservation func(ctx context.Context, acquire bool) (time.Time, bool, error),
) (PreviewDraftObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return stagePreviewDraft(ctx, plan, notes, jwt, reservation, client, apiOrigin, time.Now)
}

func stagePreviewDraft(ctx context.Context, plan PreviewDraftPlan, notes []byte, jwt io.Reader,
	reservation func(context.Context, bool) (time.Time, bool, error), client *http.Client, origin string, now func() time.Time,
) (out PreviewDraftObservation, err error) {
	if err := plan.Validate(); err != nil {
		return out, err
	}
	const maxNotes = 64 << 10
	if reservation == nil || len(notes) == 0 || len(notes) > maxNotes || !utf8.Valid(notes) || contracts.SHA256(notes) != plan.NotesSHA256 {
		return out, contracts.Reject(contracts.CodeInvalid, "draft staging requires the approved notes and a durable reservation")
	}
	out = PreviewDraftObservation{State: "unconfirmed", Tag: plan.Tag}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	root := "/repos/" + plan.Repository.Owner + "/" + plan.Repository.Name
	p := &probe{client: client, origin: origin}
	target := Target{Scope: plan.Scope, Owner: plan.Repository.Owner, Repository: plan.Repository.Name,
		RepositoryID: plan.Repository.ID, HeadRepositoryID: plan.Repository.ID, HeadSHA: plan.Revision,
		Deadline: now().Add(35 * time.Second)}
	payload, err := json.Marshal(struct {
		Tag        string `json:"tag_name"`
		Name       string `json:"name"`
		Commit     string `json:"target_commitish"`
		Notes      string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Latest     string `json:"make_latest"`
	}{Tag: plan.Tag, Name: plan.Tag, Commit: plan.Revision, Notes: string(notes), Draft: true, Prerelease: true, Latest: "false"})
	if err != nil {
		return out, err
	}
	app, err := withVerifiedRepositoryApp(ctx, target, plan.Installation, "release-draft", "contents", jwt, client, origin, apiVersion, now, plan.BotID,
		func(ctx context.Context, api *appScopeHTTP, token string, expires time.Time) error {
			tag, why := readReleaseTag(ctx, p, root, plan.Tag, plan.Revision)
			if why != "" {
				out.Reason = why
				return nil
			}
			at, _, err := reservation(ctx, false)
			if err != nil {
				return err
			}
			existing, why := findPreviewRelease(ctx, api, root, token, plan.Tag)
			switch {
			case why != "":
				out.Reason = why
				return nil
			case existing != nil:
				confirmPreviewDraft(ctx, &out, p, root, plan, tag, *existing, at, now())
				return nil
			case !at.IsZero():
				out.Reason = "prior_draft_attempt_unconfirmed"
				return nil
			}
			if confirm, why := readReleaseTag(ctx, p, root, plan.Tag, plan.Revision); why != "" || confirm != tag {
				out.Reason = "release_tag_changed_before_staging"
				return nil
			}
			if !now().Before(expires) || ctx.Err() != nil {
				out.Reason = "staging_window_ended"
				return nil
			}
			at, fresh, err := reservation(ctx, true)
			if err != nil {
				return err
			}
			if !fresh || at.IsZero() {
				out.Reason = "prior_draft_attempt_unconfirmed"
				return nil
			}
			var acknowledged previewDraft
			if _, _, why := api.request(ctx, http.MethodPost, root+"/releases", token, string(payload), http.StatusCreated, &acknowledged); why != "" {
				out.Reason = "draft_creation_outcome_unknown"
				return nil
			}
			var stored previewDraft
			if acknowledged.ID == 0 {
				out.Reason = "draft_creation_outcome_unknown"
				return nil
			}
			path := root + "/releases/" + strconv.FormatUint(acknowledged.ID, 10)
			if _, _, why := api.request(ctx, http.MethodGet, path, token, "", http.StatusOK, &stored); why != "" || stored.ID != acknowledged.ID {
				out.Reason = "draft_creation_outcome_unknown"
				return nil
			}
			confirmPreviewDraft(ctx, &out, p, root, plan, tag, stored, at, now())
			return nil
		})
	out.App = &app
	if app.State != "verified" {
		out.State, out.Reason, out.ReleaseID = "unconfirmed", app.Reason, 0
	}
	return out, err
}

func findPreviewRelease(ctx context.Context, api *appScopeHTTP, root, token, tag string) (*previewDraft, string) {
	var found *previewDraft
	for page := 1; page <= maxPages; page++ {
		var releases []previewDraft
		path := fmt.Sprintf("%s/releases?per_page=%d&page=%d", root, pageSize, page)
		header, _, why := api.request(ctx, http.MethodGet, path, token, "", http.StatusOK, &releases)
		if why != "" {
			return nil, why
		}
		if releases == nil || len(releases) > pageSize {
			return nil, "release_inventory_unconfirmed"
		}
		for _, release := range releases {
			if release.Tag == tag {
				if found != nil {
					return nil, "release_tag_has_multiple_records"
				}
				found = &release
			}
		}
		if !nextLink.MatchString(strings.Join(header.Values("Link"), ",")) {
			return found, ""
		}
	}
	return nil, "release_inventory_limit"
}

func confirmPreviewDraft(ctx context.Context, out *PreviewDraftObservation, p *probe, root string, plan PreviewDraftPlan,
	tag releaseObject, draft previewDraft, reservedAt, now time.Time,
) {
	if !matchesPreviewDraft(plan, draft, reservedAt, now) {
		out.Reason = "draft_not_attributed_to_this_reservation"
		return
	}
	if current, why := readReleaseTag(ctx, p, root, plan.Tag, plan.Revision); why != "" || current != tag {
		out.Reason = "release_tag_changed_during_staging"
		return
	}
	out.State, out.ReleaseID = "draft_observed", draft.ID
}

func matchesPreviewDraft(plan PreviewDraftPlan, draft previewDraft, reservedAt, now time.Time) bool {
	return !reservedAt.IsZero() && draft.ID != 0 && draft.Tag == plan.Tag && draft.Name == plan.Tag &&
		draft.Draft != nil && *draft.Draft && draft.Prerelease != nil && *draft.Prerelease && draft.PublishedAt.IsZero() &&
		draft.Body != nil && contracts.SHA256([]byte(*draft.Body)) == plan.NotesSHA256 &&
		draft.Author.ID == plan.BotID && draft.Author.Type == "Bot" && !draft.CreatedAt.IsZero() &&
		!draft.CreatedAt.Before(reservedAt.Truncate(time.Second)) && !draft.CreatedAt.After(now)
}
