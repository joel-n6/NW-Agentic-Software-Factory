package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestHostedSecurityRequiresTwoAuthenticatedRecords(t *testing.T) {
	e, pr := inputs(t)
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: pr.RepositoryID}
	id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 48, PullNumber: 3, Base: baseSHA, Head: headSHA}
	event, summary, receipt, commit, codeReceipt := hostedTestEvents(t)
	for _, name := range []string{"valid", "ready pair", "different signoff", "app footer", "app legacy signoff", "app changed", "app stale", "code pending", "code findings", "code unresolved", "code stale", "missing code flags", "missing code summary", "code extra line", "auto edited", "auto duplicate", "auto findings", "auto unknown heading", "separate code receipt", "code only", "edited code receipt", "altered code receipt", "earlier setup", "edited setup", "setup alone", "later setup", "appended text", "duplicate setup", "wrong setup app", "forged bot", "wrong app", "edited", "stale", "contradiction", "missing receipt", "duplicate", "wrong base", "changed PR", "ambiguous short id", "paginated", "unknown footer", "retargeted", "summary only"} {
		t.Run(name, func(t *testing.T) {
			s, r := summary, receipt
			events := []hostedEvent{commit, s, r}
			notice := event(8, setupNotice)
			notice.Created = observedTime.Add(-1)
			notice.Updated = notice.Created
			switch name {
			case "ready pair", "different signoff", "app footer", "app legacy signoff", "app changed", "app stale", "code pending", "code findings", "code unresolved", "code stale", "missing code flags", "missing code summary", "code extra line":
				code := codeReceipt
				signoff := "Can't wait for the next one!"
				if name == "different signoff" {
					signoff = "Nice work."
				}
				if name == "code extra line" {
					signoff += "\nOther text."
				}
				code.Body = strings.Replace(code.Body, "More of your lovely PRs please.", signoff, 1)
				if strings.HasPrefix(name, "app ") {
					prefix, _, _ := strings.Cut(codeReceipt.Body, "<details>")
					code.Body = prefix + testAppFooter
					if name != "app legacy signoff" {
						code.Body = strings.Replace(code.Body, "More of your lovely PRs please.", "You're on a roll.", 1)
					}
					if name == "app changed" {
						code.Body += " extra"
					}
					if name == "app stale" {
						code.Body = strings.Replace(code.Body, headSHA, newSHA, 1)
					}
				}
				state := fmt.Sprintf(`"code_review":{"commit_sha":%q,"has_any_findings":false,"has_unresolved_findings":false,"status":"completed"},`, headSHA)
				switch name {
				case "code pending":
					state = strings.Replace(state, "completed", "running", 1)
				case "code findings":
					state = strings.Replace(state, "false", "true", 1)
				case "code unresolved":
					state = strings.Replace(state, `"has_unresolved_findings":false`, `"has_unresolved_findings":true`, 1)
				case "code stale":
					state = strings.Replace(state, headSHA, newSHA, 1)
				case "missing code flags":
					state = strings.ReplaceAll(state, "false", "null")
				case "missing code summary", "app legacy signoff":
					state = ""
				}
				events[1].Body = strings.Replace(s.Body, `"security_review"`, state+`"security_review"`, 1)
				events[2].Body = strings.Replace(r.Body, receiptMarker, autoReceiptMarker, 1)
				events = append(events, code)
			case "auto edited", "auto duplicate", "auto findings", "auto unknown heading":
				events[2].Body = strings.Replace(r.Body, receiptMarker, autoReceiptMarker, 1)
				switch name {
				case "auto edited":
					events[2].Updated = r.Updated.Add(1)
				case "auto duplicate":
					events = append(events, r)
				case "auto findings":
					events[2].Body = strings.Replace(events[2].Body, "No security issues", "Some security issues", 1)
				case "auto unknown heading":
					events[2].Body = strings.Replace(events[2].Body, "Automatically triggered", "Unknown", 1)
				}
			case "separate code receipt", "code only", "edited code receipt", "altered code receipt":
				code := codeReceipt
				if name == "edited code receipt" {
					code.Updated = code.Updated.Add(1)
				}
				if name == "altered code receipt" {
					code.Body += "other"
				}
				if name == "code only" {
					events = events[:2]
				}
				events = append(events, code)
			case "earlier setup", "edited setup", "setup alone", "later setup", "appended text", "duplicate setup", "wrong setup app":
				switch name {
				case "edited setup":
					notice.Updated = observedTime
				case "later setup":
					notice.Created = observedTime.Add(1)
					notice.Updated = notice.Created
				case "appended text":
					notice.Body += " extra"
				case "wrong setup app":
					notice.App.ID++
				}
				events = []hostedEvent{commit, s, notice, r}
				if name == "setup alone" {
					events = events[:3]
				}
				if name == "duplicate setup" {
					events = append(events[:3], notice, r)
				}

			case "forged bot":
				events[2].User.ID++
			case "wrong app":
				events[1].App.ID++
			case "edited":
				events[2].Updated = observedTime.Add(1)
			case "stale":
				events[1].Body = strings.ReplaceAll(s.Body, headSHA, newSHA)
			case "contradiction":
				events[1].Body = strings.Replace(s.Body, "null", "true", 1)
			case "missing receipt":
				events[2].Body = receiptMarker + "Completed."
			case "duplicate":
				events = append(events, r)
			case "wrong base":
				events = events[1:]
			case "unknown footer":
				events[2].Body += " extra"
			case "retargeted":
				events = append(events, hostedEvent{Event: "base_ref_changed"})
			case "summary only":
				events = events[:2]
			}
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.RequestURI() {
				case testRepo + "/pulls/3":
					reads++
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					if name == "changed PR" && reads == 2 {
						body = strings.Replace(body, headSHA, newSHA, 1)
					}
					fmt.Fprint(w, body)
				case testRepo + "/issues/3/timeline?per_page=100":
					if name == "paginated" {
						w.Header().Set("Link", "more")
					}
					json.NewEncoder(w).Encode(events)
				case testRepo + "/commits/" + headSHA[:10]:
					sha := headSHA
					if name == "ambiguous short id" {
						sha = newSHA
					}
					fmt.Fprintf(w, `{"sha":%q}`, sha)
				default:
					http.NotFound(w, req)
				}
			}))
			defer server.Close()
			out, err := readHostedSecurity(t.Context(), &probe{client: server.Client(), origin: server.URL}, repo, "main", id)
			if name == "valid" || name == "ready pair" || name == "different signoff" || name == "app footer" || name == "separate code receipt" || name == "earlier setup" {
				if err != nil || out.Pull != id || out.Receipt != receipt.URL || out.Outcome != "no_issues_reported" {
					t.Fatalf("readback: %+v %v", out, err)
				}
			} else if err == nil {
				t.Fatal("accepted ambiguous evidence")
			}
		})
	}
}

// Public Connector help text from #74, comment 7824144557.
const testAppFooter = "<details> <summary>ℹ️ About Codex in GitHub</summary>\n<br/>\n\nCodex has been enabled to automatically review pull requests in this repo. Reviews are triggered when you\n- Open a pull request for review\n- Mark a draft as ready\n- Comment \"@codex review\".\n\nIf Codex has suggestions, it will comment; otherwise it will react with 👍.\n\n\n\n\nWhen you [sign up for Codex through ChatGPT](https://openai.com/codex), Codex can also answer questions or update the PR, like \"@codex address that feedback\".\n            \n</details>"

// Static Connector boilerplate from factory-publish-test-a PR 7, comment 7664636269.
const testFooter = "\n_Only the user who started this review can view the report in Codex._\n\n<details> <summary>ℹ️ About Codex security reviews in GitHub</summary>\n<br/>\n\nThis is an experimental Codex feature. Security reviews are triggered when:\n- You comment \"@codex security review\"\n- A regular code review gets triggered (for example, \"@codex review\" or when a PR is opened), and you’re opted in so security review runs alongside code review\n\nOnce complete, Codex will leave suggestions, or a comment if no findings are found.\n\n\n</details>"

func hostedTestEvents(t *testing.T) (func(uint64, string) hostedEvent, hostedEvent, hostedEvent, hostedEvent, hostedEvent) {
	event := func(n uint64, body string) hostedEvent {
		ev := hostedEvent{ID: n, Event: "commented", Body: body, Created: observedTime, Updated: observedTime, URL: fmt.Sprintf("https://github.com/fixture/example/pull/3#issuecomment-%d", n)}
		ev.App.ID, ev.App.Slug = connectorApp, "chatgpt-codex-connector"
		ev.User.ID, ev.User.Type, ev.User.Login = connectorBot, "Bot", "chatgpt-codex-connector[bot]"
		return ev
	}
	summary := event(1, fmt.Sprintf(summaryMarker+"\n"+`<!-- codex-review-state:v1 {"security_review":{"commit_sha":%q,"status":"completed","has_any_findings":null}} -->
<!-- codex-security-review:v1 {"headSha":%q,"repository":"fixture/example","pullRequestNumber":3,"status":"completed"} -->`, headSHA, headSHA))
	receipt := event(2, receiptMarker+"Security review completed. No security issues were found in this pull request.\n\n**Reviewed commit:** `"+headSHA[:10]+"`\n\n[View security finding report](https://chatgpt.com/codex/cloud/tasks/task_example)\n"+testFooter)
	commit := hostedEvent{Event: "committed", SHA: headSHA}
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"parents":[{"sha":%q}]}`, baseSHA)), &commit); err != nil {
		t.Fatal(err)
	}
	codeReceipt := event(9, codeOnlyMarker+headSHA+"`\n\n"+"<details> <summary>ℹ️ About Codex in GitHub</summary>\n<br/>\n\n[Your team has set up Codex to review pull requests in this repo](https://chatgpt.com/codex/cloud/settings/general). Reviews are triggered when you\n- Open a pull request for review\n- Mark a draft as ready\n- Comment \"@codex review\".\n\nIf Codex has suggestions, it will comment; otherwise it will react with 👍.\n\n\n\n\nCodex can also answer questions or update the PR. Try commenting \"@codex address that feedback\".\n            \n</details>")

	return event, summary, receipt, commit, codeReceipt
}

// PR #84 received a clean code comment before the final commit. Its older
// security receipt arrived after that push. Neither is evidence for the head.
func TestHostedReviewAcrossLinearPush(t *testing.T) {
	e, pr := inputs(t)
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: pr.RepositoryID}
	id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 48, PullNumber: 3, Base: baseSHA, Head: headSHA}
	event, summary, receipt, first, code := hostedTestEvents(t)
	_, _, _, last, _ := hostedTestEvents(t)
	first.SHA = newSHA
	last.Parents[0].SHA = newSHA
	state := fmt.Sprintf(`"code_review":{"commit_sha":%q,"has_any_findings":false,"has_unresolved_findings":false,"status":"completed"},`, headSHA)
	summary.Body = strings.Replace(summary.Body, `"security_review"`, state+`"security_review"`, 1)
	code.Body = strings.Replace(code.Body, "More of your lovely PRs please.", "Nice work.", 1)
	code.Body = strings.Replace(code.Body, headSHA, headSHA[:10], 1)
	old := event(10, strings.Replace(code.Body, headSHA[:10], newSHA[:10], 1))
	oldSecurity := event(11, strings.Replace(receipt.Body, headSHA[:10], newSHA[:10], 1))
	for _, name := range []string{"fresh pair", "prior only", "edited", "wrong producer", "unrelated", "ambiguous", "no summary", "no security", "force push", "future commit"} {
		t.Run(name, func(t *testing.T) {
			events := []hostedEvent{first, summary, old, last, oldSecurity, code, receipt}
			switch name {
			case "prior only":
				events[5] = hostedEvent{}
			case "edited":
				events[2].Updated = old.Created.Add(1)
			case "wrong producer":
				events[2].App.ID++
			case "unrelated":
				events[2].Body = strings.Replace(old.Body, newSHA[:10], baseSHA[:10], 1)
			case "ambiguous":
				collision := first
				collision.SHA = newSHA[:10] + headSHA[10:]
				// Give each commit its own parents slice.
				_, _, _, middle, _ := hostedTestEvents(t)
				middle.SHA = newSHA
				middle.Parents[0].SHA = collision.SHA
				events = append([]hostedEvent{collision, middle}, events[1:]...)
			case "no summary":
				events[1].Body = strings.Replace(summary.Body, state, "", 1)
			case "no security":
				events = events[:6]
			case "force push":
				events = append(events, hostedEvent{Event: "head_ref_force_pushed"})
			case "future commit":
				events[0], events[2] = events[2], events[0]
			}
			got, _, err := pairHosted(t.Context(), events, repo, id)
			if name == "fresh pair" {
				if err != nil || got.Receipt != receipt.URL || got.Pull != id {
					t.Fatalf("current receipt: %+v %v", got, err)
				}
			} else if err == nil {
				t.Fatal("accepted incomplete or inconsistent review history")
			}
		})
	}
}
