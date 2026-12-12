package github

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type CandidateBuildPlan struct {
	SchemaVersion int                              `json:"schema_version"`
	Scope         contracts.Scope                  `json:"scope"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Settings      string                           `json:"settings_revision"`
	Revision      string                           `json:"source_revision"`
	Cutoff        time.Time                        `json:"window_cutoff"`
	Selection     string                           `json:"selection_sha256"`
	Installation  AppInstallationTarget            `json:"installation"`
}

func (p CandidateBuildPlan) Intent() (string, error) {
	app := p.Installation
	if p.SchemaVersion != contracts.Version || p.Scope.Validate() != nil || p.Repository.Validate() != nil ||
		!contracts.IsDigest(p.Settings) || !revision.MatchString(p.Revision) || p.Cutoff.IsZero() ||
		!contracts.IsDigest(p.Selection) || app.SchemaVersion != contracts.Version ||
		app.AppID == 0 || app.InstallationID == 0 || app.AccountID == 0 {
		return "", contracts.Reject(contracts.CodeInvalid, "candidate dispatch needs exact repository, source, selection and App identities")
	}
	digest, err := contracts.Digest(p)
	return "nwaf-build-" + digest, err
}

type CandidateBuildDispatch struct {
	State  string               `json:"state"`
	Reason string               `json:"reason,omitempty"`
	Intent string               `json:"intent"`
	RunID  uint64               `json:"run_id,string,omitempty"`
	RunURL string               `json:"run_url,omitempty"`
	App    *AppScopeObservation `json:"app_scope,omitempty"`
}

// DispatchCandidateBuild can enqueue one run on the protected source. The
// caller must verify the retained selection and durably consume the intent.
func DispatchCandidateBuild(ctx context.Context, plan CandidateBuildPlan, jwt io.Reader,
	reserve func(context.Context) (bool, error)) (CandidateBuildDispatch, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return dispatchCandidateBuild(ctx, plan, jwt, reserve, client, apiOrigin, time.Now)
}

func dispatchCandidateBuild(ctx context.Context, plan CandidateBuildPlan, jwt io.Reader,
	reserve func(context.Context) (bool, error), client *http.Client, origin string, now func() time.Time,
) (out CandidateBuildDispatch, err error) {
	intent, err := plan.Intent()
	if err != nil {
		return out, err
	}
	if reserve == nil {
		return out, contracts.Reject(contracts.CodeInvalid, "candidate dispatch needs a durable reservation")
	}
	out.State, out.Intent = "unconfirmed", intent
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	fullName := plan.Repository.Owner + "/" + plan.Repository.Name
	root := "/repos/" + fullName
	p := &probe{client: client, origin: origin}
	target := Target{Scope: plan.Scope, Owner: plan.Repository.Owner, Repository: plan.Repository.Name,
		RepositoryID: plan.Repository.ID, HeadRepositoryID: plan.Repository.ID, BaseBranch: "main",
		HeadSHA: plan.Revision, Deadline: now().Add(40 * time.Second)}
	body, err := json.Marshal(struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}{Ref: "main", Inputs: map[string]string{"revision": plan.Revision, "release_intent": intent}})
	if err != nil {
		return out, err
	}
	app, err := withVerifiedRepositoryApp(ctx, target, plan.Installation, "candidate-build", "actions", jwt,
		client, origin, apiVersion, now, 0, func(ctx context.Context, api *appScopeHTTP, token string, expires time.Time) error {
			var repo struct {
				repository
				Default string `json:"default_branch"`
			}
			var branch struct {
				Name      string `json:"name"`
				Protected *bool  `json:"protected"`
				Commit    struct {
					SHA string `json:"sha"`
				} `json:"commit"`
			}
			var workflow struct {
				ID    uint64 `json:"id"`
				Path  string `json:"path"`
				State string `json:"state"`
			}
			if _, why := p.get(ctx, root, &repo); why != "" || repo.ID != plan.Repository.ID ||
				!strings.EqualFold(repo.FullName, fullName) || repo.Default != "main" {
				out.Reason = "default_source_unconfirmed"
				return nil
			}
			if _, why := p.get(ctx, root+"/actions/workflows/release-candidate.yml", &workflow); why != "" ||
				workflow.ID == 0 || workflow.Path != candidateWorkflow || workflow.State != "active" {
				out.Reason = "candidate_workflow_unconfirmed"
				return nil
			}
			if _, why := p.get(ctx, root+"/branches/main", &branch); why != "" ||
				branch.Name != "main" || branch.Protected == nil || !*branch.Protected || branch.Commit.SHA != plan.Revision {
				out.Reason = "protected_source_changed"
				return nil
			}
			if !now().Before(expires) || ctx.Err() != nil {
				out.Reason = "dispatch_window_ended"
				return nil
			}
			ok, err := reserve(ctx)
			if err != nil {
				return err
			}
			if !ok {
				out.Reason = "prior_dispatch_reserved"
				return nil
			}
			var ack struct {
				ID uint64 `json:"workflow_run_id"`
			}
			endpoint := root + "/actions/workflows/" + strconv.FormatUint(workflow.ID, 10) + "/dispatches"
			_, status, why := api.request(ctx, http.MethodPost, endpoint, token, string(body), http.StatusOK, &ack)
			if status == http.StatusNoContent {
				// Older dispatch responses confirm acceptance without identifying the run.
				out.State = "dispatch_acknowledged"
				return nil
			}
			if why != "" || ack.ID == 0 {
				out.Reason = "dispatch_outcome_unknown"
				return nil
			}
			out.State, out.RunID = "dispatch_acknowledged", ack.ID
			out.RunURL = "https://github.com/" + fullName + "/actions/runs/" + strconv.FormatUint(ack.ID, 10)
			return nil
		})
	out.App = &app
	if app.State != "verified" {
		out.State, out.Reason = "unconfirmed", app.Reason
	}
	return out, err
}
