package github

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const candidateWorkflow = ".github/workflows/release-candidate.yml"

type ReleaseBuildTarget struct {
	Repository         contracts.PublicGitHubRepository
	Branch             string
	Revision           string
	SelectedAt         time.Time
	DispatchReservedAt time.Time
	RunID              uint64
	Attempt            uint64
	Intent             string
}

type ReleaseBuild struct {
	SchemaVersion int                              `json:"schema_version"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	State         string                           `json:"state"`
	Reason        string                           `json:"reason,omitempty"`
	Revision      string                           `json:"revision"`
	WorkflowID    uint64                           `json:"workflow_id,string,omitempty"`
	RunID         uint64                           `json:"run_id,string"`
	Attempt       uint64                           `json:"attempt,string"`
	RunURL        string                           `json:"run_url,omitempty"`
	ArtifactID    uint64                           `json:"artifact_id,string,omitempty"`
	ArtifactName  string                           `json:"artifact_name,omitempty"`
	ZipSHA256     string                           `json:"artifact_zip_sha256,omitempty"`
	ObservedAt    time.Time                        `json:"observed_at"`
}

type candidateRun struct {
	ID           uint64     `json:"id"`
	Attempt      uint64     `json:"run_attempt"`
	WorkflowID   uint64     `json:"workflow_id"`
	Path         string     `json:"path"`
	Title        string     `json:"display_title"`
	Event        string     `json:"event"`
	Head         string     `json:"head_sha"`
	Branch       string     `json:"head_branch"`
	Repo         repository `json:"repository"`
	HeadRepo     repository `json:"head_repository"`
	Status       string     `json:"status"`
	Conclusion   string     `json:"conclusion"`
	CreatedAt    time.Time  `json:"created_at"`
	RunStartedAt time.Time  `json:"run_started_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type candidateArtifact struct {
	ID        uint64    `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size_in_bytes"`
	Digest    string    `json:"digest"`
	Expired   *bool     `json:"expired"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Run       struct {
		ID             uint64 `json:"id"`
		Repository     uint64 `json:"repository_id"`
		HeadRepository uint64 `json:"head_repository_id"`
		Branch         string `json:"head_branch"`
		Head           string `json:"head_sha"`
	} `json:"workflow_run"`
}

// ObserveReleaseBuild attributes Actions metadata to one signed selection.
// Attestation and downloaded archive verification are separate checks.
func ObserveReleaseBuild(ctx context.Context, target ReleaseBuildTarget) (ReleaseBuild, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeReleaseBuild(ctx, &probe{client: client, origin: apiOrigin}, target, time.Now)
}

func observeReleaseBuild(ctx context.Context, p *probe, t ReleaseBuildTarget, now func() time.Time) (out ReleaseBuild, err error) {
	if t.Repository.Validate() != nil || t.Branch != "main" || !revision.MatchString(t.Revision) ||
		t.SelectedAt.IsZero() || t.SelectedAt.After(now()) || t.RunID == 0 || t.Attempt == 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "supply a recorded selection for the protected main build and exact run attempt")
	}
	out = ReleaseBuild{SchemaVersion: contracts.Version, Repository: t.Repository, State: "hold",
		RunID: t.RunID, Attempt: t.Attempt, Revision: t.Revision}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) (ReleaseBuild, error) {
		out.Reason = reason
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullName := t.Repository.Owner + "/" + t.Repository.Name
	root := "/repos/" + fullName
	var repo struct {
		appRepository
		DefaultBranch string `json:"default_branch"`
	}
	if _, why := p.get(ctx, root, &repo); why != "" {
		return hold(why)
	}
	if repo.ID != t.Repository.ID || !strings.EqualFold(repo.FullName, fullName) || repo.Visibility != "public" ||
		!appFalse(repo.Private) || !appFalse(repo.Archived) || !appFalse(repo.Disabled) {
		return hold("repository_identity_unconfirmed")
	}
	out.Repository.Owner, out.Repository.Name, _ = strings.Cut(repo.FullName, "/")
	fullName = repo.FullName
	root = "/repos/" + fullName
	if repo.DefaultBranch != t.Branch {
		return hold("candidate_default_branch_unconfirmed")
	}
	var branch struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
	}
	if _, why := p.get(ctx, root+"/branches/"+t.Branch, &branch); why != "" {
		return hold(why)
	}
	if branch.Name != t.Branch || branch.Protected == nil || !*branch.Protected {
		return hold("candidate_branch_protection_unconfirmed")
	}
	runID, attempt := strconv.FormatUint(t.RunID, 10), strconv.FormatUint(t.Attempt, 10)
	runPath := root + "/actions/runs/" + runID
	attemptPath := runPath + "/attempts/" + attempt
	var run candidateRun
	if _, why := p.get(ctx, attemptPath, &run); why != "" {
		return hold(why)
	}
	if run.ID != t.RunID || run.Attempt != t.Attempt || run.WorkflowID == 0 || !candidateWorkflowPath(run.Path) ||
		run.Event != "workflow_dispatch" || run.Head != t.Revision || run.Branch != t.Branch || run.Repo.ID != t.Repository.ID ||
		run.HeadRepo.ID != t.Repository.ID || !strings.EqualFold(run.Repo.FullName, fullName) ||
		!strings.EqualFold(run.HeadRepo.FullName, fullName) || !run.CreatedAt.After(t.SelectedAt) ||
		(t.Intent != "" && (run.Title != t.Intent || run.CreatedAt.Before(t.DispatchReservedAt.Truncate(time.Second)))) {
		return hold("candidate_run_identity_unconfirmed")
	}
	out.WorkflowID = run.WorkflowID
	out.RunURL = "https://github.com/" + fullName + "/actions/runs/" + runID + "/attempts/" + attempt
	if run.Status != "completed" {
		return hold("candidate_run_incomplete")
	}
	if run.Conclusion != "success" || run.RunStartedAt.Before(run.CreatedAt) ||
		run.UpdatedAt.Before(run.RunStartedAt) || run.UpdatedAt.After(now()) {
		return hold("candidate_run_success_unconfirmed")
	}
	name := "release-candidate-darwin-arm64-" + attempt
	var artifacts struct {
		Total     *int                `json:"total_count"`
		Artifacts []candidateArtifact `json:"artifacts"`
	}
	header, why := p.get(ctx, runPath+"/artifacts?name="+url.QueryEscape(name)+"&per_page=2", &artifacts)
	if why != "" {
		return hold(why)
	}
	if artifacts.Total == nil || *artifacts.Total != 1 || len(artifacts.Artifacts) != 1 || header.Get("Link") != "" {
		return hold("candidate_artifact_not_unique")
	}
	a := artifacts.Artifacts[0]
	digest, _ := strings.CutPrefix(a.Digest, "sha256:")
	if a.ID == 0 || a.Name != name || a.Size <= 0 || !contracts.IsDigest(digest) || digest == a.Digest ||
		a.Run.ID != t.RunID || a.Run.Repository != t.Repository.ID || a.Run.HeadRepository != t.Repository.ID ||
		a.Run.Branch != t.Branch || a.Run.Head != t.Revision || a.CreatedAt.Before(run.RunStartedAt) ||
		a.CreatedAt.After(run.UpdatedAt) {
		return hold("candidate_artifact_identity_unconfirmed")
	}
	if !appFalse(a.Expired) || !a.ExpiresAt.After(now()) {
		return hold("candidate_artifact_unavailable")
	}
	out.State, out.ArtifactID, out.ArtifactName, out.ZipSHA256 = "artifact_observed", a.ID, a.Name, digest
	return out, nil
}

func candidateWorkflowPath(path string) bool {
	if path == candidateWorkflow {
		return true
	}
	workflow, ref, found := strings.Cut(path, "@")
	return found && workflow == candidateWorkflow && (ref == "main" || ref == "refs/heads/main")
}
