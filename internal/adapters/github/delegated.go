package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// DelegatedTarget is assembled by the independent service from its pinned
// policy and a verified, read-only acceptance receipt.
type DelegatedTarget struct {
	Journey                               *contracts.JourneyGrant
	Repair                                *AcceptedRepair
	Repository                            contracts.PublicGitHubRepository
	Pull                                  contracts.ReviewPullIdentity
	Branch, Strategy, Directory, Criteria string
	Submitter                             contracts.GitHubReviewer
	Issue, PublisherBotID                 uint64
	Profiles                              contracts.ReviewProfiles
}

func delegatedChecks(profiles contracts.ReviewProfiles) [7]contracts.ReviewCheck {
	return [7]contracts.ReviewCheck{
		{Name: "check", AppID: 15368}, {Name: "Dependency review", AppID: 15368},
		{Name: "Go checks", AppID: 15368}, {Name: "Model gateway fixture", AppID: 15368},
		profiles.Code, profiles.Security, {Name: contracts.SoloCheckName, AppID: profiles.Code.AppID},
	}
}

func delegatedRules(rules []mergeProtectionRule, profiles contracts.ReviewProfiles) bool {
	if !profiles.Solo || profiles.Validate() != nil || profiles.Code.Name != "Codex code review" || profiles.Security.Name != "Codex Security" {
		return false
	}
	var protected bool
	required := map[string]uint64{}
	for _, rule := range rules {
		p := rule.Parameters
		switch rule.Type {
		case "pull_request":
			if p.Approvals == nil || *p.Approvals != 0 || !appFalse(p.LastPush) || p.Resolve == nil || !*p.Resolve {
				return false
			}
			protected = true
		case "required_status_checks":
			if p.Strict == nil || !*p.Strict || p.Checks == nil {
				return false
			}
			for _, c := range *p.Checks {
				if c.AppID == nil || *c.AppID <= 0 || required[c.Name] != 0 {
					return false
				}
				required[c.Name] = uint64(*c.AppID)
			}
		}
	}
	for _, check := range delegatedChecks(profiles) {
		if required[check.Name] != check.AppID {
			return false
		}
	}
	// A new host requirement needs explicit support before unattended use.
	return protected && len(required) == 7
}

type delegatedFile struct {
	Name     string `json:"filename"`
	Previous string `json:"previous_filename"`
	Status   string `json:"status"`
	Patch    string `json:"patch"`
	Changes  int    `json:"changes"`
}

// The pilot only modifies existing small Markdown files in one owner-selected
// docs subtree. No rename, creation, deletion, binary change or partial list.
func delegatedFiles(dir string, count int, files []delegatedFile) bool {
	if count != len(files) || count < 1 || count > 5 || !strings.HasPrefix(dir, "docs/") || !contracts.ValidProposalPath(dir) {
		return false
	}
	total := 0
	seen := map[string]bool{}
	for _, f := range files {
		if !contracts.ValidProposalPath(f.Name) || !strings.HasPrefix(f.Name, dir+"/") || !strings.HasSuffix(f.Name, ".md") || f.Previous != "" || f.Status != "modified" || seen[f.Name] || f.Patch == "" || f.Changes <= 0 || f.Changes > 100 {
			return false
		}
		total += f.Changes
		seen[f.Name] = true
	}
	return total <= 100
}

func delegatedCI(t DelegatedTarget, runs []checkRun) ([4]uint64, error) {
	var ids [4]uint64
	checks := delegatedChecks(t.Profiles)
	for i, c := range checks[:4] {
		for _, r := range runs {
			if r.Name != c.Name {
				continue
			}
			if ids[i] != 0 || r.ID == 0 || r.App.ID != c.AppID || r.HeadSHA != t.Pull.Head || r.Status != "completed" || r.Conclusion != "success" || r.CompletedAt == nil || r.CompletedAt.IsZero() {
				return ids, hostedHold("CI result ambiguous or incomplete")
			}
			for _, id := range ids {
				if id == r.ID {
					return ids, hostedHold("duplicate CI result")
				}
			}
			ids[i] = r.ID
		}
		if ids[i] == 0 {
			return ids, hostedHold("missing required CI result")
		}
	}
	return ids, nil
}

// ObserveDelegatedReview is read-only. A signed-in, repository-confined reader
// is mandatory. Never exchange missing GitHub evidence for operator assertions.
func ObserveDelegatedReview(ctx context.Context, t DelegatedTarget) (string, error) {
	return observeWithReferences(ctx, t, nil)
}

// ObserveTrialReferences extracts only public identifiers from the very
// observation that produced the proof. No extra GitHub reads are issued.
func ObserveTrialReferences(ctx context.Context, t DelegatedTarget) (string, contracts.TrialReferences, error) {
	var refs contracts.TrialReferences
	digest, err := observeWithReferences(ctx, t, &refs)
	if err != nil {
		return "", contracts.TrialReferences{}, err
	}
	return digest, refs, nil
}

func observeWithReferences(ctx context.Context, t DelegatedTarget, refs *contracts.TrialReferences) (string, error) {
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	if !ok || reader.root != root || (t.Repair != nil || t.Journey != nil) && reader.service == nil || t.Issue == 0 || t.PublisherBotID == 0 || t.Submitter.Validate() != nil || !contracts.IsDigest(t.Criteria) {
		return "", hostedHold("missing signed-in review context")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeDelegatedReview(ctx, &probe{client: client, origin: apiOrigin}, t, refs)
}

func delegatedInventory(ctx context.Context, p *probe, t DelegatedTarget, root string, allowed func(string, int, []delegatedFile) bool) ([]delegatedFile, []checkRun, error) {
	pr := fmt.Sprintf("%s/pulls/%d", root, t.Pull.PullNumber)
	rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, t.Branch)
	if err != nil || !delegatedRules(rules, t.Profiles) {
		return nil, nil, hostedHold("required checks or human requirements differ")
	}
	if _, err := readTrustedIssue(ctx, p, t); err != nil {
		return nil, nil, hostedHold("task identity or criteria changed")
	}
	var detail struct {
		Author   appAccount `json:"user"`
		Files    int        `json:"changed_files"`
		Comments *int       `json:"review_comments"`
	}
	if _, why := p.get(ctx, pr, &detail); why != "" || detail.Author.ID != t.PublisherBotID || detail.Author.Type != "Bot" || detail.Comments == nil || *detail.Comments != 0 {
		return nil, nil, hostedHold("publisher or review threads need inspection")
	}
	var reviews []reviewResponse
	if h, why := p.get(ctx, pr+"/reviews?per_page=100", &reviews); why != "" || len(h.Values("Link")) != 0 || reviews == nil || len(reviews) != 0 {
		return nil, nil, hostedHold("additional review requires a human")
	}
	var files []delegatedFile
	if h, why := p.get(ctx, pr+"/files?per_page=100", &files); why != "" || len(h.Values("Link")) != 0 || !allowed(t.Directory, detail.Files, files) {
		return nil, nil, hostedHold("change exceeds the delegated file scope")
	}
	var checks struct {
		Count *int       `json:"total_count"`
		Runs  []checkRun `json:"check_runs"`
	}
	if h, why := p.get(ctx, root+"/commits/"+t.Pull.Head+"/check-runs?filter=all&per_page=100", &checks); why != "" || len(h.Values("Link")) != 0 || checks.Count == nil || *checks.Count != len(checks.Runs) || len(checks.Runs) >= 100 {
		return nil, nil, hostedHold("incomplete checks")
	}
	return files, checks.Runs, nil
}

func observeDelegatedReview(ctx context.Context, p *probe, t DelegatedTarget, refs *contracts.TrialReferences) (string, error) {
	return readDelegatedReview(ctx, p, t, refs, nil)
}

func readDelegatedReview(ctx context.Context, p *probe, t DelegatedTarget, refs *contracts.TrialReferences, state *RepairReviewState) (string, error) {
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	confirm := func() error { return confirmOpenReviewPull(ctx, p, t.Repository, t.Branch, t.Strategy, t.Pull) }
	if err := confirm(); err != nil {
		return "", err
	}
	allowed := delegatedFiles
	if t.Journey != nil {
		if !t.journeyReady() {
			return "", hostedHold("journey grant changed")
		}
		allowed = journeyFiles
	}
	if t.Repair != nil {
		if err := t.confirmAcceptedRepair(ctx, p); err != nil {
			return "", err
		}
		allowed = acceptedPercentFile
	}
	files, runs, err := delegatedInventory(ctx, p, t, root, allowed)
	if err != nil {
		return "", err
	}
	ids, err := delegatedCI(t, runs)
	if err != nil && refs != nil {
		if h := failedTrialChecks(t, runs); h.Valid() && confirm() == nil {
			return "", &TrialCheckHold{Observation: h, cause: err}
		}
	}
	if err != nil {
		return "", err
	}
	security, err := readHostedSecurity(ctx, p, t.Repository, t.Branch, t.Pull)
	if err != nil {
		return "", err
	}
	var timeline []readyEvent
	h, why := p.get(ctx, fmt.Sprintf("%s/issues/%d/timeline?per_page=100", root, t.Pull.PullNumber), &timeline)
	if why != "" || len(h.Values("Link")) != 0 || len(timeline) >= 100 {
		return "", hostedHold("incomplete hosted code history")
	}
	events := make([]hostedEvent, len(timeline))
	for i, event := range timeline {
		events[i] = event.hostedEvent
	}
	again, _, err := pairHosted(ctx, events, t.Repository, t.Pull)
	if err != nil || again != security {
		return "", hostedHold("hosted reviews changed")
	}
	var code string
	var codeID, securityID uint64
	clean := false
	parent := t.Pull.Base
	for _, e := range events {
		if e.Event == "committed" {
			parent = e.SHA
		}
		if e.Event != "commented" || e.User.ID != connectorBot {
			continue
		}
		if e.URL == security.Receipt {
			securityID = e.ID
		}
		if e.URL == security.Summary {
			clean = cleanCodeSummary(e.Body, t.Pull.Head)
		}
		if short, _ := codeReceiptRevision(e.Body); short != "" {
			// pairHosted authenticated this same timeline and required a fresh pair.
			if !strings.HasPrefix(t.Pull.Head, short) {
				continue
			}
			if code != "" || parent != t.Pull.Head {
				return "", hostedHold("ambiguous code receipt")
			}
			var commit struct {
				SHA string `json:"sha"`
			}
			if _, why := p.get(ctx, root+"/commits/"+short, &commit); why != "" || commit.SHA != t.Pull.Head {
				return "", hostedHold("code receipt abbreviation unresolved")
			}
			codeID = e.ID
			code = contracts.SHA256([]byte(e.URL + "\n" + e.Body))
		}
	}
	if code == "" || !clean {
		return "", hostedHold("missing independent clean code completion")
	}
	if err := confirm(); err != nil {
		return "", err
	}
	proof, err := contracts.Digest(struct {
		Code     string
		Security contracts.HostedSecurity
		CI       [4]uint64
		Files    []delegatedFile
	}{code, security, ids, files})
	if err != nil {
		return "", err
	}
	if t.Repair != nil {
		if err := t.confirmRepairReviews(p, timeline, runs, proof, state); err != nil {
			return "", err
		}
	}
	if refs != nil {
		r := contracts.TrialReferences{Repository: t.Repository, Application: t.Profiles.Code.AppID, Code: codeID, Security: securityID}
		for i, id := range ids {
			r.Checks[i] = strconv.FormatUint(id, 10)
		}
		if !r.Valid() {
			return "", hostedHold("missing public evidence references")
		}
		*refs = r
	}
	return proof, nil
}

// ConfirmDelegatedMerge additionally requires all three service-bound checks.
// Host enforcement still makes the final merge decision.
func ConfirmDelegatedMerge(ctx context.Context, t DelegatedTarget, digest string) error {
	report, err := ObserveOpenReviews(ctx, t.Pull.Scope, t.Repository, t.Branch, t.Pull.PullNumber, t.Profiles, t.Strategy)
	if err != nil {
		return err
	}
	if report.SoloPolicy == nil || !report.MatchesDisposition(t.Pull, digest) {
		return hostedHold("service checks absent or stale")
	}
	return ConfirmOpenReviewPull(ctx, t.Repository, t.Branch, t.Strategy, t.Pull)
}

// MachinePlan distinguishes a service attestation from a human disposition
// even in GitHub's check details. No producer or binding may be changed.
func MachinePlan(plan ReviewCheckPlan) (ReviewCheckPlan, error) {
	if plan.Policy == nil {
		return ReviewCheckPlan{}, hostedHold("policy check required")
	}
	policy := *plan.Policy
	plan.Policy = &policy
	for _, check := range []*PlannedReviewCheck{&plan.Code, &plan.Security, plan.Policy} {
		if check.Rule != "required_with_current_branch" || check.Payload.Conclusion != "success" {
			return ReviewCheckPlan{}, hostedHold("strict service check required")
		}
		check.Payload.Output.Summary = serviceSummary
	}
	return plan, nil
}

const serviceSummary = "The independent review service verified the delegated policy and evidence for this exact revision. No human approval is asserted."

// TrialCheckHold carries only failed or skipped results for display. Callers
// still receive a verifier error and no proof.
type TrialCheckHold struct {
	Observation contracts.TrialCIHold
	cause       error
}

func (e *TrialCheckHold) Error() string { return "required CI failed or was skipped" }
func (e *TrialCheckHold) Unwrap() error { return e.cause }

func failedTrialChecks(t DelegatedTarget, runs []checkRun) contracts.TrialCIHold {
	var empty contracts.TrialCIHold
	h := contracts.TrialCIHold{Repository: t.Repository}
	checks := delegatedChecks(t.Profiles)
	seen := map[uint64]bool{}
	for i, c := range checks[:4] {
		found := false
		for _, r := range runs {
			if r.Name != c.Name {
				continue
			}
			if found || r.HeadSHA != t.Pull.Head || r.App.ID != c.AppID || r.ID == 0 || seen[r.ID] {
				return empty
			}
			found = true
			seen[r.ID] = true
			if r.Status != "completed" || r.CompletedAt == nil || r.CompletedAt.IsZero() {
				continue
			}
			switch r.Conclusion {
			case "failure", "timed_out", "action_required", "startup_failure":
				h.Outcomes[i] = "failed"
			case "skipped":
				h.Outcomes[i] = "skipped"
			default:
				continue
			}
			h.Checks[i] = strconv.FormatUint(r.ID, 10)
		}
	}
	if !h.Valid() {
		return empty
	}
	return h
}
