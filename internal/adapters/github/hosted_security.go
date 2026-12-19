package github

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const connectorApp = 1144995
const connectorBot = 199175422

type hostedEvent struct {
	NodeID  string `json:"node_id"`
	Event   string `json:"event"`
	SHA     string `json:"sha"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
	ID      uint64    `json:"id"`
	Body    string    `json:"body"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
	URL     string    `json:"html_url"`
	User    struct {
		ID    uint64 `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	App struct {
		ID   uint64 `json:"id"`
		Slug string `json:"slug"`
	} `json:"performed_via_github_app"`
}

func hostedHold(why string) error {
	return contracts.Reject(contracts.CodeConflict, "hosted review unconfirmed: "+why)
}

// ReadHostedSecurity authenticates GitHub via HTTPS and the publisher via
// GitHub-assigned identities. No operator-supplied comment or URL is read.
func ReadHostedSecurity(ctx context.Context, repo contracts.PublicGitHubRepository, branch string, id contracts.ReviewPullIdentity) (contracts.HostedSecurity, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return readHostedSecurity(ctx, &probe{client: client, origin: apiOrigin}, repo, branch, id)
}

func readHostedSecurity(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch string, id contracts.ReviewPullIdentity) (contracts.HostedSecurity, error) {
	var empty contracts.HostedSecurity
	if repo.Validate() != nil || !validRef(branch) || id.Validate() != nil {
		return empty, hostedHold("invalid target")
	}
	root := "/repos/" + repo.Owner + "/" + repo.Name
	confirm := func() error {
		var pr pull
		if _, why := p.get(ctx, fmt.Sprintf("%s/pulls/%d", root, id.PullNumber), &pr); why != "" {
			return hostedHold(why)
		}
		if !matchesOpenReviewPull(pr, repo, branch, id) {
			return hostedHold("PR or refs changed")
		}
		return nil
	}
	if err := confirm(); err != nil {
		return empty, err
	}
	var events []hostedEvent
	headers, why := p.get(ctx, fmt.Sprintf("%s/issues/%d/timeline?per_page=100", root, id.PullNumber), &events)
	if why != "" {
		return empty, hostedHold(why)
	}
	if len(headers.Values("Link")) > 0 || len(events) >= 100 {
		return empty, hostedHold("timeline exceeds supported scope")
	}
	evidence, short, err := pairHosted(ctx, events, repo, id)
	if err != nil {
		return empty, err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if _, why := p.get(ctx, root+"/commits/"+short, &commit); why != "" || commit.SHA != id.Head {
		return empty, hostedHold("receipt abbreviation unresolved")
	}
	if err := confirm(); err != nil {
		return empty, err
	}
	return evidence, nil
}

const setupNotice = "To use Codex here, [create an environment for this repo](https://chatgpt.com/codex/cloud/settings/environments)."
const summaryMarker = "<!-- codex-pull-request-review-summary -->"

// Only the exact historic #45 template may accompany a supervised security
// receipt without code state. It never satisfies delegated code review.
const codeOnlyMarker = "<!-- codex-review-receipt:v1 -->\n\nCodex Review: Didn't find any major issues. More of your lovely PRs please.\n\n**Reviewed commit:** `"
const codeOnlyFooterSHA256 = "fe9b47a70617eecb2b96a3d4b7d9a7446312ba5acbb1c89f7c7fa6269c06bbdf"

const codeReceiptPrefix = "<!-- codex-review-receipt:v1 -->\n\nCodex Review: "
const receiptMarker = "<!-- codex-review-receipt:v1 -->\n\n### 🛡️ Codex Security Review\n\n"
const autoReceiptMarker = "<!-- codex-review-receipt:v1 -->\n\n### 🛡️ Codex Security Review · _Automatically triggered_\n\n"

// The v1 envelope identifies the review and revision. The sentence and
// help text are presentation only. Never derive an outcome from them.
var codeEnvelope = regexp.MustCompile("^" + regexp.QuoteMeta(codeReceiptPrefix) +
	"[^\\r\\n]+\\n\\n\\*\\*Reviewed commit:\\*\\* `([0-9a-f]{10,128})`\\n\\n")

func codeReceiptRevision(body string) (short string, legacy bool) {
	m := codeEnvelope.FindStringSubmatch(body)
	if m == nil || strings.Count(body, "**Reviewed commit:**") != 1 ||
		strings.Count(body, "<!--") != 1 || strings.Count(body, "<details") != 1 ||
		strings.Count(body, "</details>") != 1 {
		return "", false
	}
	footer := body[len(m[0]):]
	if !strings.HasPrefix(footer, "<details>") || !strings.HasSuffix(footer, "</details>") {
		return "", false
	}
	return m[1], strings.HasPrefix(body, codeOnlyMarker) && contracts.SHA256([]byte(footer)) == codeOnlyFooterSHA256
}

var cleanReceipt = regexp.MustCompile("^Security review completed\\. No security issues were found in this pull request\\.\n\n\\*\\*Reviewed commit:\\*\\* `([0-9a-f]{10,128})`\n\n\\[View security finding report\\]\\(https://chatgpt\\.com/codex/cloud/tasks/task_[A-Za-z0-9_]+\\)\n")

// Pin the experimental v1 explanatory footer so additional text or
// changed producer semantics require review instead of prefix matching.
const footerSHA256 = "2ec96f4e5c52fd30c88cf8b07606846b9c7b358e198529b48d85e7278c7f4457"

func pairHosted(ctx context.Context, events []hostedEvent, repo contracts.PublicGitHubRepository, id contracts.ReviewPullIdentity) (contracts.HostedSecurity, string, error) {
	var empty contracts.HostedSecurity
	var summary, receipt, setup hostedEvent
	var requireCodeSummary, currentCode, priorCode bool
	full := repo.Owner + "/" + repo.Name
	parent := id.Base
	short := ""
	for index, ev := range events {
		switch ev.Event {
		case "base_ref_changed", "base_ref_deleted", "head_ref_changed", "head_ref_force_pushed", "base_ref_force_pushed", "head_ref_deleted", "head_ref_restored":
			return empty, "", hostedHold("history changed")
		case "committed":
			if len(ev.Parents) != 1 || ev.Parents[0].SHA != parent || !revision.MatchString(ev.SHA) {
				return empty, "", hostedHold("expected linear change from exact base")
			}
			parent = ev.SHA
		case "commented":
			if ev.User.ID != connectorBot {
				continue
			}
			if ev.App.ID != connectorApp || ev.App.Slug != "chatgpt-codex-connector" || ev.User.Login != "chatgpt-codex-connector[bot]" || ev.User.Type != "Bot" || ev.ID == 0 || ev.URL != fmt.Sprintf("https://github.com/%s/pull/%d#issuecomment-%d", full, id.PullNumber, ev.ID) || ev.Created.IsZero() || ev.Updated.Before(ev.Created) {
				return empty, "", hostedHold("publisher or comment mismatch")
			}
			switch {
			case ev.Body == setupNotice:
				// This authenticated setup reply can precede a successful retry.
				// It can never stand in for either part of the review.
				if setup.ID != 0 || receipt.ID != 0 || !ev.Created.Equal(ev.Updated) {
					return empty, "", hostedHold("ambiguous connector setup notice")
				}
				setup = ev
			case strings.HasPrefix(ev.Body, summaryMarker):
				if summary.ID != 0 || !matchesSummary(ev.Body, full, id, "completed") {
					return empty, "", hostedHold("missing or contradictory completion")
				}
				summary = ev
			case strings.HasPrefix(ev.Body, codeReceiptPrefix):
				revision, legacy := codeReceiptRevision(ev.Body)
				if revision == "" || !ev.Created.Equal(ev.Updated) {
					return empty, "", hostedHold("unrecognized code receipt")
				}
				// A prior review is historical only if the authenticated linear
				// timeline already contained that unique commit when it was posted.
				match := -1
				for i, entry := range events {
					if entry.Event == "committed" && strings.HasPrefix(entry.SHA, revision) {
						if match >= 0 {
							return empty, "", hostedHold("ambiguous code receipt revision")
						}
						match = i
					}
				}
				if match < 0 || match >= index {
					return empty, "", hostedHold("code receipt revision mismatch")
				}
				if events[match].SHA != id.Head {
					priorCode = true
					continue
				}
				if currentCode {
					return empty, "", hostedHold("duplicate code receipt")
				}
				currentCode = true
				requireCodeSummary = !legacy
			case strings.HasPrefix(ev.Body, receiptMarker), strings.HasPrefix(ev.Body, autoReceiptMarker):
				body, ok := strings.CutPrefix(ev.Body, receiptMarker)
				if !ok {
					body = strings.TrimPrefix(ev.Body, autoReceiptMarker)
				}
				match := cleanReceipt.FindStringSubmatch(body)
				if match == nil || contracts.SHA256([]byte(body[len(match[0]):])) != footerSHA256 || !ev.Created.Equal(ev.Updated) || strings.Count(ev.Body, "**Reviewed commit:**") != 1 {
					return empty, "", hostedHold("expected unedited explicit clean receipt")
				}
				if !strings.HasPrefix(id.Head, match[1]) {
					continue
				}
				if parent != id.Head || receipt.ID != 0 {
					return empty, "", hostedHold("ambiguous receipt")
				}
				short, receipt = match[1], ev
			default:
				return empty, "", hostedHold("unrecognized connector comment")
			}
		}
	}
	if setup.ID != 0 && (setup.ID == summary.ID || setup.ID == receipt.ID || !setup.Created.Before(receipt.Created)) {
		return empty, "", hostedHold("setup notice requires a later receipt")
	}
	if parent != id.Head || summary.ID == 0 || receipt.ID == 0 || receipt.ID == summary.ID || receipt.Created.Before(summary.Created) || receipt.Created.After(summary.Updated) {
		return empty, "", hostedHold("no matching completion and receipt")
	}
	if priorCode && !currentCode {
		return empty, "", hostedHold("missing current code receipt")
	}
	if (priorCode || requireCodeSummary) && !cleanCodeSummary(summary.Body, id.Head) {
		return empty, "", hostedHold("missing clean code summary")
	}
	completed := summary.Updated
	var history string
	if completed.Sub(receipt.Created) > time.Minute {
		completed, history = originalCompletion(ctx, summary, receipt.Created, full, id)
		if completed.IsZero() || completed.Before(receipt.Created) || completed.Sub(receipt.Created) > time.Minute || !contracts.IsDigest(history) {
			return empty, "", hostedHold("no matching completion in authenticated summary history")
		}
	}
	return contracts.HostedSecurity{HistoryDigest: history, Repository: repo, Pull: id, AppID: connectorApp, BotID: connectorBot, Summary: summary.URL, Receipt: receipt.URL, SummaryDigest: contracts.SHA256([]byte(summary.Body)), ReceiptDigest: contracts.SHA256([]byte(receipt.Body)), CompletedAt: completed, ReceiptAt: receipt.Created, Outcome: "no_issues_reported"}, short, nil
}

type reviewState struct {
	Head       string `json:"commit_sha"`
	Status     string `json:"status"`
	Any        *bool  `json:"has_any_findings"`
	Unresolved *bool  `json:"has_unresolved_findings"`
}

func parseSummaryLine(line, name string, v any) bool {
	s, ok := strings.CutPrefix(line, "<!-- "+name+":v1 ")
	s, end := strings.CutSuffix(s, " -->")
	return ok && end && json.Unmarshal([]byte(s), v) == nil
}

func cleanCodeSummary(body, head string) bool {
	lines := strings.SplitN(body, "\n", 3)
	var state struct {
		Code reviewState `json:"code_review"`
	}
	if len(lines) < 2 || !parseSummaryLine(lines[1], "codex-review-state", &state) {
		return false
	}
	c := state.Code
	return c.Head == head && c.Status == "completed" && c.Any != nil && !*c.Any && c.Unresolved != nil && !*c.Unresolved
}

func matchesSummary(body, full string, id contracts.ReviewPullIdentity, status string) bool {
	lines := strings.SplitN(body, "\n", 4)
	if len(lines) < 3 || lines[0] != summaryMarker || strings.Count(body, "<!-- codex-security-review:") != 1 || strings.Count(body, "<!-- codex-review-state:") != 1 {
		return false
	}
	var state struct {
		Security reviewState `json:"security_review"`
	}
	var review struct {
		Head       string `json:"headSha"`
		Repository string `json:"repository"`
		Number     uint64 `json:"pullRequestNumber"`
		Status     string `json:"status"`
	}
	s := &state.Security
	return parseSummaryLine(lines[1], "codex-review-state", &state) && parseSummaryLine(lines[2], "codex-security-review", &review) &&
		s.Head == id.Head && s.Status == status && (s.Any == nil || !*s.Any) && (s.Unresolved == nil || !*s.Unresolved) &&
		review.Head == id.Head && review.Repository == full && review.Number == id.PullNumber && review.Status == status
}
