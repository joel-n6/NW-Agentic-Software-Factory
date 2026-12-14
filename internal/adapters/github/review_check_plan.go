package github

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type PlannedReviewCheck struct {
	Role     string                `json:"role"`
	Producer contracts.ReviewCheck `json:"producer"`
	Rule     string                `json:"active_rule"`
	Payload  ReviewCheckPayload    `json:"payload"`
}

// ReviewCheckPayload is intentionally limited to public, decision-related
// fields. Raw findings, notes, transcripts, and identities stay local.
type ReviewCheckPayload struct {
	Name       string `json:"name"`
	Head       string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	ExternalID string `json:"external_id"`
	Output     struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"output"`
}

type ReviewCheckPlan struct {
	SchemaVersion int                              `json:"schema_version"`
	State         string                           `json:"state"`
	Repository    contracts.PublicGitHubRepository `json:"repository"`
	Pull          contracts.ReviewPullIdentity     `json:"pull"`
	Branch        string                           `json:"branch"`
	Policy        *PlannedReviewCheck              `json:"policy,omitempty"`
	Code          PlannedReviewCheck               `json:"code"`
	Security      PlannedReviewCheck               `json:"security"`
}

// PreviewReviewChecks inspects public rules and describes two possible check
// payloads. Its caller verifies the original signed decisions and live PR.
func PreviewReviewChecks(ctx context.Context, repo contracts.PublicGitHubRepository, pull contracts.ReviewPullIdentity,
	branch string, profiles contracts.ReviewProfiles, statementSHA, code, security string) (ReviewCheckPlan, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return previewReviewChecks(ctx, &probe{client: client, origin: apiOrigin}, repo, pull, branch, profiles, statementSHA, code, security)
}

func previewReviewChecks(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, pull contracts.ReviewPullIdentity,
	branch string, profiles contracts.ReviewProfiles, statementSHA, code, security string) (ReviewCheckPlan, error) {
	var out ReviewCheckPlan
	knownOutcome := func(outcome string) bool { return outcome == "accepted" || outcome == "changes_required" }
	if repo.Validate() != nil || pull.Validate() != nil || !validRef(branch) || profiles.Validate() != nil ||
		profiles.Code.AppID != profiles.Security.AppID || profiles.Code.Name == profiles.Security.Name ||
		!contracts.IsDigest(statementSHA) || !knownOutcome(code) || !knownOutcome(security) {
		return out, contracts.Reject(contracts.CodeInvalid, "review check preview requires two distinct contexts from one dedicated App and exact dispositions")
	}
	type rule struct {
		Type       string `json:"type"`
		Parameters struct {
			Strict *bool `json:"strict_required_status_checks_policy"`
			Checks *[]struct {
				Name  string  `json:"context"`
				AppID *uint64 `json:"integration_id"`
			} `json:"required_status_checks"`
		} `json:"parameters"`
	}
	root := "/repos/" + repo.Owner + "/" + repo.Name
	rules, err := stagedBranchRules[rule](ctx, p, root, branch)
	if err != nil {
		return out, err
	}
	out = ReviewCheckPlan{SchemaVersion: contracts.Version, State: "preview", Repository: repo, Pull: pull, Branch: branch}
	type entry struct {
		item          *PlannedReviewCheck
		profile       contracts.ReviewCheck
		role, outcome string
	}
	entries := []entry{
		{&out.Code, profiles.Code, "code", code},
		{&out.Security, profiles.Security, "security", security},
	}
	if profiles.Solo {
		out.Policy = &PlannedReviewCheck{}
		outcome := "changes_required"
		if code == "accepted" && security == "accepted" {
			outcome = "accepted"
		}
		entries = append(entries, entry{out.Policy, contracts.ReviewCheck{Name: contracts.SoloCheckName, AppID: profiles.Code.AppID}, "policy", outcome})
	}
	for _, check := range entries {
		binding := "not_required"
		conflict := false
		for _, rule := range rules {
			if rule.Type != "required_status_checks" {
				continue
			}
			if rule.Parameters.Checks == nil || rule.Parameters.Strict == nil {
				return ReviewCheckPlan{}, contracts.Reject(contracts.CodeUnknown, "required check rule readback is incomplete")
			}
			for _, active := range *rule.Parameters.Checks {
				if active.Name != check.profile.Name {
					continue
				}
				if active.AppID == nil || *active.AppID != check.profile.AppID {
					conflict = true
				} else if *rule.Parameters.Strict {
					binding = "required_with_current_branch"
				} else if binding == "not_required" {
					binding = "required"
				}
			}
		}
		if conflict {
			binding = "unconfirmed_producer"
		}
		payload := reviewCheckPayload(check.profile.Name, pull.Head, check.role, statementSHA, check.outcome)
		if profiles.Solo && binding != "required_with_current_branch" {
			return ReviewCheckPlan{}, contracts.Reject(contracts.CodeConflict, "Solo requires strict App pins for all three checks")
		}
		*check.item = PlannedReviewCheck{Role: check.role, Producer: check.profile, Rule: binding, Payload: payload}
	}
	return out, nil
}

func reviewCheckPayload(name, head, role, statementSHA, outcome string) ReviewCheckPayload {
	payload := ReviewCheckPayload{Name: name, Head: head, Status: "completed",
		ExternalID: "nwaf-review-" + role + "-" + statementSHA, Conclusion: "failure"}
	payload.Output.Title = "Review requires changes"
	payload.Output.Summary = "The authorized operator recorded a hold for this review on the exact pull request head."
	if outcome == "accepted" {
		payload.Conclusion = "success"
		payload.Output.Title = "Review accepted"
		payload.Output.Summary = "The authorized operator accepted this review on the exact pull request head."
	}
	return payload
}
