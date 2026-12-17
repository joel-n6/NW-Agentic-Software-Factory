package github

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type ReviewCheckPublication struct {
	SchemaVersion int                  `json:"schema_version"`
	Role          string               `json:"role"`
	State         string               `json:"state"`
	Reason        string               `json:"reason,omitempty"`
	Check         *Check               `json:"check,omitempty"`
	App           *AppScopeObservation `json:"app_scope,omitempty"`
}

// PublishReviewCheck attempts one selected check from a freshly verified
// release plan. Reserve must durably fence another attempt for that context.
func PublishReviewCheck(ctx context.Context, plan ReviewCheckPlan, role, strategy string, pin AppInstallationTarget,
	jwt io.Reader, reserve func(context.Context) (bool, error)) (ReviewCheckPublication, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return publishReviewCheck(ctx, plan, role, strategy, pin, jwt, reserve, client, apiOrigin, time.Now)
}

func publishReviewCheck(ctx context.Context, plan ReviewCheckPlan, role, strategy string, pin AppInstallationTarget,
	jwt io.Reader, reserve func(context.Context) (bool, error), client *http.Client, origin string, now func() time.Time) (out ReviewCheckPublication, err error) {
	check := plan.Code
	if role == "security" {
		check = plan.Security
	}
	if role == "policy" && plan.Policy != nil {
		check = *plan.Policy
	}
	profiles := contracts.ReviewProfiles{Solo: plan.Policy != nil, Code: plan.Code.Producer, Security: plan.Security.Producer}
	statement, found := strings.CutPrefix(check.Payload.ExternalID, "nwaf-review-"+role+"-")
	outcome := "changes_required"
	if check.Payload.Conclusion == "success" {
		outcome = "accepted"
	}
	policyRole := role == "policy" && plan.Policy != nil && check.Producer.Name == contracts.SoloCheckName &&
		check.Producer.AppID == pin.AppID && check.Rule == "required_with_current_branch"
	expected := reviewCheckPayload(check.Producer.Name, plan.Pull.Head, role, statement, outcome)
	if check.Payload.Output.Summary == serviceSummary && plan.Policy != nil && outcome == "accepted" && check.Rule == "required_with_current_branch" {
		expected.Output.Summary = serviceSummary
	}
	if plan.SchemaVersion != contracts.Version || plan.State != "preview" ||
		(role != "code" && role != "security" && !policyRole) || check.Role != role || reserve == nil ||
		profiles.Validate() != nil || profiles.Code.Name == profiles.Security.Name ||
		profiles.Code.AppID != pin.AppID || profiles.Security.AppID != pin.AppID ||
		check.Rule == "unconfirmed_producer" || !found || !contracts.IsDigest(statement) ||
		check.Payload != expected {
		return out, contracts.Reject(contracts.CodeInvalid, "check dispatch requires a matching planned review, exact App and durable reservation")
	}
	out = ReviewCheckPublication{SchemaVersion: contracts.Version, Role: role, State: "unconfirmed"}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	p := &probe{client: client, origin: origin}
	confirm := func(ctx context.Context) error {
		return confirmOpenReviewPull(ctx, p, plan.Repository, plan.Branch, strategy, plan.Pull)
	}
	if err := confirm(ctx); err != nil {
		return out, err
	}
	root := "/repos/" + plan.Repository.Owner + "/" + plan.Repository.Name
	target := Target{Owner: plan.Repository.Owner, Repository: plan.Repository.Name, RepositoryID: plan.Repository.ID,
		HeadRepositoryID: plan.Repository.ID, HeadSHA: plan.Pull.Head, BaseSHA: plan.Pull.Base,
		BaseBranch: plan.Branch, Scope: plan.Pull.Scope, DraftID: plan.Pull.PullID, DraftNumber: plan.Pull.PullNumber,
		Deadline: now().Add(40 * time.Second), CheckName: check.Producer.Name, CheckAppID: check.Producer.AppID}
	readback := func(ctx context.Context) (*Check, string) {
		runs, _, _, reason := readDraftChecks(ctx, p, root, target)
		if reason != "" {
			return nil, reason
		}
		if len(runs) == 0 {
			return nil, "not_observed"
		}
		if len(runs) != 1 {
			return nil, "multiple_check_runs"
		}
		return matchReviewPublication(plan, check, runs[0]), ""
	}
	existing, why := readback(ctx)
	switch {
	case existing != nil:
		out.State, out.Check = "observed", existing
		return out, nil
	case why == "":
		out.State, out.Reason = "blocked", "different_check_exists"
		return out, nil
	case why != "not_observed":
		out.Reason = why
		return out, nil
	}
	body, err := json.Marshal(check.Payload)
	if err != nil {
		return out, err
	}
	app, err := withVerifiedRepositoryApp(ctx, target, pin, "review-check", "checks", jwt, client, origin, apiVersion, now, 0,
		func(ctx context.Context, api *appScopeHTTP, token string, expires time.Time) error {
			if err := confirm(ctx); err != nil {
				return err
			}
			if !now().Before(expires) {
				return contracts.Reject(contracts.CodeExpired, "review check token expired before dispatch")
			}
			reserved, err := reserve(ctx)
			if err != nil {
				return err
			}
			if !reserved {
				out.Reason = "prior_attempt_unconfirmed"
				return nil
			}
			var acknowledged checkRun
			_, _, reason := api.request(ctx, http.MethodPost, root+"/check-runs", token, string(body), http.StatusCreated, &acknowledged)
			known := acknowledged.ID
			read, why := readback(ctx)
			if read == nil || (reason == "" && known != read.ID) {
				out.Reason = "check_write_unconfirmed"
				if why != "" && why != "not_observed" {
					out.Reason = why
				}
				return nil
			}
			out.State, out.Check = "observed", read
			return nil
		})
	out.App = &app
	if app.State != "verified" {
		out.State, out.Reason = "unconfirmed", app.Reason
	}
	return out, err
}

func matchReviewPublication(plan ReviewCheckPlan, check PlannedReviewCheck, run checkRun) *Check {
	if run.ID == 0 || run.App.ID != check.Producer.AppID || run.Name != check.Producer.Name ||
		run.ExternalID != check.Payload.ExternalID || run.HeadSHA != plan.Pull.Head ||
		run.Status != "completed" || run.Conclusion != check.Payload.Conclusion || run.CompletedAt == nil || run.CompletedAt.IsZero() {
		return nil
	}
	exact := 0
	for _, pr := range run.PullRequests {
		if pr.ID != plan.Pull.PullID && pr.Number != plan.Pull.PullNumber {
			continue
		}
		if pr.ID != plan.Pull.PullID || pr.Number != plan.Pull.PullNumber || pr.Base.Ref != plan.Branch ||
			pr.Base.Repo.ID != plan.Repository.ID || pr.Head.Repo.ID != plan.Repository.ID || pr.Head.SHA != plan.Pull.Head {
			return nil
		}
		exact++
	}
	if exact != 1 {
		return nil
	}
	return &Check{ID: run.ID, Name: run.Name, AppID: run.App.ID, HeadSHA: run.HeadSHA, Status: run.Status,
		Conclusion: run.Conclusion, CompletedAt: run.CompletedAt}
}
