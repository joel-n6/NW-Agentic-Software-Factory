package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleaseBuildAttributesOneExactArtifact(t *testing.T) {
	pin := contracts.PublicGitHubRepository{Owner: "FIXTURE", Name: "Example", ID: 9007199254740993}
	target := ReleaseBuildTarget{Repository: pin, Branch: "main", Revision: headSHA,
		RunID: 50, Attempt: 2, SelectedAt: observedTime.Add(-time.Hour),
		Intent: "nwaf-build-" + contracts.SHA256([]byte("build intent")), DispatchReservedAt: observedTime.Add(-40 * time.Minute)}
	for _, tc := range []struct {
		name   string
		mutate func(*candidateRun, *[]candidateArtifact)
		reason string
	}{
		{"exact completed attempt", nil, ""},
		{"ref-qualified workflow", func(r *candidateRun, _ *[]candidateArtifact) { r.Path = candidateWorkflow + "@main" }, ""},
		{"full branch ref workflow", func(r *candidateRun, _ *[]candidateArtifact) { r.Path = candidateWorkflow + "@refs/heads/main" }, ""},
		{"different workflow ref", func(r *candidateRun, _ *[]candidateArtifact) { r.Path = candidateWorkflow + "@refs/tags/main" }, "candidate_run_identity_unconfirmed"},
		{"historic workflow", func(r *candidateRun, _ *[]candidateArtifact) { r.WorkflowID = 17 }, ""},
		{"missing workflow ID", func(r *candidateRun, _ *[]candidateArtifact) { r.WorkflowID = 0 }, "candidate_run_identity_unconfirmed"},
		{"fork", func(r *candidateRun, _ *[]candidateArtifact) { r.HeadRepo.ID++ }, "candidate_run_identity_unconfirmed"},
		{"moved source", func(r *candidateRun, _ *[]candidateArtifact) { r.Head = newSHA }, "candidate_run_identity_unconfirmed"},
		{"wrong workflow", func(r *candidateRun, _ *[]candidateArtifact) { r.Path = ".github/workflows/go.yml" }, "candidate_run_identity_unconfirmed"},
		{"run before selection", func(r *candidateRun, _ *[]candidateArtifact) { r.CreatedAt = target.SelectedAt }, "candidate_run_identity_unconfirmed"},
		{"run before dispatch reservation", func(r *candidateRun, _ *[]candidateArtifact) {
			r.CreatedAt = target.DispatchReservedAt.Add(-time.Second)
		}, "candidate_run_identity_unconfirmed"},
		{"different dispatch", func(r *candidateRun, _ *[]candidateArtifact) { r.Title = "Release candidate" }, "candidate_run_identity_unconfirmed"},
		{"attempt mismatch", func(r *candidateRun, _ *[]candidateArtifact) { r.Attempt-- }, "candidate_run_identity_unconfirmed"},
		{"in progress", func(r *candidateRun, _ *[]candidateArtifact) { r.Status = "in_progress" }, "candidate_run_incomplete"},
		{"failed", func(r *candidateRun, _ *[]candidateArtifact) { r.Conclusion = "failure" }, "candidate_run_success_unconfirmed"},
		{"ambiguous artifact", func(_ *candidateRun, a *[]candidateArtifact) { *a = append(*a, (*a)[0]) }, "candidate_artifact_not_unique"},
		{"expired artifact", func(_ *candidateRun, a *[]candidateArtifact) { (*a)[0].ExpiresAt = observedTime }, "candidate_artifact_unavailable"},
		{"prior attempt artifact", func(r *candidateRun, a *[]candidateArtifact) { (*a)[0].CreatedAt = r.RunStartedAt.Add(-time.Second) }, "candidate_artifact_identity_unconfirmed"},
		{"wrong artifact run", func(_ *candidateRun, a *[]candidateArtifact) { (*a)[0].Run.ID++ }, "candidate_artifact_identity_unconfirmed"},
		{"wrong artifact repository", func(_ *candidateRun, a *[]candidateArtifact) { (*a)[0].Run.Repository++ }, "candidate_artifact_identity_unconfirmed"},
		{"missing digest", func(_ *candidateRun, a *[]candidateArtifact) { (*a)[0].Digest = "" }, "candidate_artifact_identity_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := candidateRun{ID: 50, Attempt: 2, WorkflowID: 99, Path: candidateWorkflow, Title: target.Intent, Event: "workflow_dispatch",
				Head: target.Revision, Branch: "main", Repo: repository{ID: pin.ID, FullName: "fixture/example"},
				Status: "completed", Conclusion: "success", CreatedAt: observedTime.Add(-30 * time.Minute),
				RunStartedAt: observedTime.Add(-20 * time.Minute), UpdatedAt: observedTime.Add(-time.Minute)}
			r.HeadRepo = r.Repo
			unexpired := false
			a := candidateArtifact{ID: 80, Name: "release-candidate-darwin-arm64-2", Size: 1024,
				Digest: "sha256:" + contracts.SHA256([]byte("test archive ZIP")), Expired: &unexpired,
				CreatedAt: observedTime.Add(-5 * time.Minute), ExpiresAt: observedTime.Add(time.Hour)}
			a.Run.ID, a.Run.Repository, a.Run.HeadRepository = r.ID, pin.ID, pin.ID
			a.Run.Branch, a.Run.Head = r.Branch, r.Head
			artifacts := []candidateArtifact{a}
			if tc.mutate != nil {
				tc.mutate(&r, &artifacts)
			}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.Header.Get("Authorization") != "" {
					t.Errorf("build readback attempted a privileged or mutating request")
				}
				switch req.URL.Path {
				case "/repos/" + pin.Owner + "/" + pin.Name:
					_, _ = w.Write([]byte(`{"id":9007199254740993,"full_name":"fixture/example","archived":false,
						"disabled":false,"private":false,"visibility":"public","default_branch":"main"}`))
				case testRepo + "/branches/main":
					_, _ = w.Write([]byte(`{"name":"main","protected":true}`))
				case testRepo + "/actions/runs/50/attempts/2":
					_ = json.NewEncoder(w).Encode(r)
				case testRepo + "/actions/runs/50/artifacts":
					if req.URL.Query().Get("name") != a.Name {
						t.Error("artifact enumeration did not pin the requested attempt")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(artifacts), "artifacts": artifacts})
				default:
					t.Errorf("unexpected request: %s", req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer s.Close()
			out, err := observeReleaseBuild(t.Context(), &probe{client: s.Client(), origin: s.URL}, target, func() time.Time { return observedTime })
			if err != nil || out.Reason != tc.reason {
				t.Fatalf("unexpected build result: %+v, %v", out, err)
			}
			if tc.reason == "" && (out.State != "artifact_observed" || out.ArtifactID != a.ID || "sha256:"+out.ZipSHA256 != a.Digest) {
				t.Fatalf("exact build and artifact identity lost: %+v", out)
			}
			if tc.reason == "" && (out.Repository.Owner+"/"+out.Repository.Name != "fixture/example" ||
				out.Repository.ID != pin.ID || out.WorkflowID != r.WorkflowID ||
				!strings.Contains(out.RunURL, "/fixture/example/actions/runs/")) {
				t.Fatalf("canonical repository and historic workflow identity lost: %+v", out)
			}
			if tc.reason != "" && (out.State != "hold" || out.ArtifactID != 0 || out.ZipSHA256 != "") {
				t.Fatalf("held build leaked an accepted artifact: %+v", out)
			}
		})
	}
}

func TestReleaseBuildRequiresProtectedDefaultMain(t *testing.T) {
	target := ReleaseBuildTarget{
		Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 42},
		Branch:     "main", Revision: headSHA, RunID: 50, Attempt: 2, SelectedAt: observedTime.Add(-time.Hour),
	}
	for _, tc := range []struct {
		name, defaultBranch, branch, reason string
	}{
		{"different default branch", "develop", "", "candidate_default_branch_unconfirmed"},
		{"unprotected main", "main", `{"name":"main","protected":false}`, "candidate_branch_protection_unconfirmed"},
		{"missing protection state", "main", `{"name":"main"}`, "candidate_branch_protection_unconfirmed"},
		{"unrelated protected branch", "main", `{"name":"develop","protected":true}`, "candidate_branch_protection_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.URL.Path == testRepo:
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": 42, "full_name": "fixture/example", "archived": false,
						"disabled": false, "private": false, "visibility": "public", "default_branch": tc.defaultBranch,
					})
				case req.URL.Path == testRepo+"/branches/main" && tc.branch != "":
					_, _ = w.Write([]byte(tc.branch))
				default:
					t.Errorf("unexpected request: %s", req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer s.Close()
			out, err := observeReleaseBuild(t.Context(), &probe{client: s.Client(), origin: s.URL}, target, func() time.Time { return observedTime })
			if err != nil || out.State != "hold" || out.Reason != tc.reason || out.ArtifactID != 0 {
				t.Fatalf("invalid branch state reached release verification: %+v, %v", out, err)
			}
		})
	}
}
