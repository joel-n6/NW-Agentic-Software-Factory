package github

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type PublicReleaseTarget struct {
	Build       VerifiedCandidateArchive
	Tag         string
	NotesSHA256 string
	ApprovedAt  time.Time
}

type PublicReleaseObservation struct {
	SchemaVersion int                              `json:"schema_version"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Tag           string                           `json:"tag"`
	Revision      string                           `json:"revision"`
	State         string                           `json:"state"`
	Reason        string                           `json:"reason,omitempty"`
	ReleaseID     uint64                           `json:"release_id,string,omitempty"`
	URL           string                           `json:"url,omitempty"`
	PublishedAt   time.Time                        `json:"published_at,omitzero"`
	Immutable     *bool                            `json:"immutable,omitempty"`
	Assets        []PublishedReleaseAsset          `json:"assets,omitempty"`
	ObservedAt    time.Time                        `json:"observed_at"`
}

type PublishedReleaseAsset struct {
	ID     uint64 `json:"id,string"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type publicRelease struct {
	ID          uint64    `json:"id"`
	Tag         string    `json:"tag_name"`
	Body        *string   `json:"body"`
	Draft       *bool     `json:"draft"`
	Prerelease  *bool     `json:"prerelease"`
	Immutable   *bool     `json:"immutable"`
	PublishedAt time.Time `json:"published_at"`
}

type releaseObject struct {
	SHA  string `json:"sha"`
	Type string `json:"type"`
}

var releaseTag = regexp.MustCompile(`^v[0-9][A-Za-z0-9.-]{1,94}$`)

// ObservePublicRelease compares GitHub's published metadata to an authorized
// preview. The asset digests come from GitHub's release asset records.
func ObservePublicRelease(ctx context.Context, target PublicReleaseTarget) (PublicReleaseObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observePublicRelease(ctx, &probe{client: client, origin: apiOrigin}, target, time.Now)
}

func observePublicRelease(ctx context.Context, p *probe, t PublicReleaseTarget, now func() time.Time) (out PublicReleaseObservation, err error) {
	b := t.Build
	if b.SchemaVersion != contracts.Version || b.Repository.Validate() != nil || !revision.MatchString(b.Revision) ||
		!releaseTag.MatchString(t.Tag) || strings.Contains(t.Tag, "..") || strings.HasSuffix(t.Tag, ".lock") ||
		!contracts.IsDigest(t.NotesSHA256) || !contracts.IsDigest(b.ArchiveSHA256) || !contracts.IsDigest(b.SBOMSHA256) ||
		t.ApprovedAt.IsZero() || t.ApprovedAt.After(now()) {
		return out, contracts.Reject(contracts.CodeInvalid, "publication readback requires a dated approval for an exact preview")
	}
	out = PublicReleaseObservation{SchemaVersion: contracts.Version, Repository: b.Repository,
		Tag: t.Tag, Revision: b.Revision, State: "hold"}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) (PublicReleaseObservation, error) {
		out.Reason = reason
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullName := b.Repository.Owner + "/" + b.Repository.Name
	root := "/repos/" + fullName
	var repo appRepository
	if _, why := p.get(ctx, root, &repo); why != "" {
		return hold(why)
	}
	if repo.ID != b.Repository.ID || !strings.EqualFold(repo.FullName, fullName) || repo.Visibility != "public" ||
		!appFalse(repo.Private) || !appFalse(repo.Archived) || !appFalse(repo.Disabled) {
		return hold("repository_identity_unconfirmed")
	}
	readRelease := func() (publicRelease, string) {
		var release publicRelease
		if _, why := p.get(ctx, root+"/releases/tags/"+url.PathEscape(t.Tag), &release); why != "" {
			if why == "resource_unavailable" {
				return release, "public_release_unavailable"
			}
			return release, why
		}
		if release.ID == 0 || release.Tag != t.Tag || !appFalse(release.Draft) ||
			release.Prerelease == nil || !*release.Prerelease || release.Body == nil ||
			!release.PublishedAt.After(t.ApprovedAt) || release.PublishedAt.After(now()) {
			return release, "preview_identity_unconfirmed"
		}
		if contracts.SHA256([]byte(*release.Body)) != t.NotesSHA256 {
			return release, "release_notes_differ"
		}
		return release, ""
	}
	release, why := readRelease()
	if why != "" {
		return hold(why)
	}
	tag, why := readReleaseTag(ctx, p, root, t.Tag, b.Revision)
	if why != "" {
		return hold(why)
	}
	assets, why := readReleaseAssets(ctx, p, root, release.ID, b)
	if why != "" {
		return hold(why)
	}
	repeated, why := readRelease()
	if why != "" || repeated.ID != release.ID || !repeated.PublishedAt.Equal(release.PublishedAt) {
		return hold("release_changed_during_readback")
	}
	if current, why := readReleaseTag(ctx, p, root, t.Tag, b.Revision); why != "" || current != tag {
		return hold("tag_changed_during_readback")
	}
	if current, why := readReleaseAssets(ctx, p, root, release.ID, b); why != "" || current != assets {
		return hold("assets_changed_during_readback")
	}
	out.State, out.ReleaseID, out.PublishedAt, out.Immutable = "publication_observed", release.ID, release.PublishedAt, repeated.Immutable
	out.URL = "https://github.com/" + fullName + "/releases/tag/" + url.PathEscape(t.Tag)
	out.Assets = assets[:]
	return out, nil
}

func readReleaseTag(ctx context.Context, p *probe, root, tag, source string) (releaseObject, string) {
	var ref struct {
		Ref    string        `json:"ref"`
		Object releaseObject `json:"object"`
	}
	if _, why := p.get(ctx, root+"/git/ref/tags/"+url.PathEscape(tag), &ref); why != "" {
		return releaseObject{}, why
	}
	if ref.Ref != "refs/tags/"+tag || !revision.MatchString(ref.Object.SHA) {
		return releaseObject{}, "release_tag_identity_unconfirmed"
	}
	commit := ref.Object
	if ref.Object.Type == "tag" {
		var annotated struct {
			SHA    string        `json:"sha"`
			Tag    string        `json:"tag"`
			Object releaseObject `json:"object"`
		}
		if _, why := p.get(ctx, root+"/git/tags/"+ref.Object.SHA, &annotated); why != "" {
			return releaseObject{}, why
		}
		if annotated.SHA != ref.Object.SHA || annotated.Tag != tag {
			return releaseObject{}, "release_tag_identity_unconfirmed"
		}
		commit = annotated.Object
	}
	if commit.Type != "commit" || commit.SHA != source {
		return releaseObject{}, "release_tag_points_to_different_commit"
	}
	return ref.Object, ""
}

func readReleaseAssets(ctx context.Context, p *probe, root string, id uint64, build VerifiedCandidateArchive) (out [3]PublishedReleaseAsset, why string) {
	var assets []struct {
		ID     uint64 `json:"id"`
		Name   string `json:"name"`
		State  string `json:"state"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	}
	path := root + "/releases/" + strconv.FormatUint(id, 10) + "/assets?per_page=4"
	header, why := p.get(ctx, path, &assets)
	if why != "" {
		return out, why
	}
	if len(assets) != len(out) || header.Get("Link") != "" {
		return out, "release_asset_set_differs"
	}
	want := approvedReleaseAssets(build)
	seen := make(map[uint64]bool, len(out))
	for i, expected := range want {
		for _, asset := range assets {
			if asset.Name == expected.Name && asset.State == "uploaded" && asset.Size > 0 && asset.ID != 0 &&
				asset.Digest == "sha256:"+expected.SHA256 && !seen[asset.ID] {
				out[i] = PublishedReleaseAsset{ID: asset.ID, Name: asset.Name, SHA256: expected.SHA256}
				seen[asset.ID] = true
				break
			}
		}
		if out[i].ID == 0 {
			return [3]PublishedReleaseAsset{}, "release_asset_digest_unconfirmed"
		}
	}
	return out, ""
}

func approvedReleaseAssets(build VerifiedCandidateArchive) [3]PublishedReleaseAsset {
	return [3]PublishedReleaseAsset{
		{Name: candidateArchive, SHA256: build.ArchiveSHA256},
		{Name: candidateArchive + ".sha256", SHA256: contracts.SHA256([]byte(candidateChecksum(build.ArchiveSHA256)))},
		{Name: candidateArchive + ".spdx.json", SHA256: build.SBOMSHA256},
	}
}

// PreviewAsset identifies one of the three files pinned by the approval.
func PreviewAsset(build VerifiedCandidateArchive, role string) (PublishedReleaseAsset, error) {
	assets := approvedReleaseAssets(build)
	switch role {
	case "archive":
		return assets[0], nil
	case "checksum":
		return assets[1], nil
	case "sbom":
		return assets[2], nil
	default:
		return PublishedReleaseAsset{}, contracts.Reject(contracts.CodeInvalid, "select archive, checksum, or sbom")
	}
}
