package github

import (
	"encoding/json"
	"fmt"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDelegatedSevenRequiredChecks(t *testing.T) {
	p := contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42}}
	checks := delegatedChecks(p)
	rules := func(skip int, human int) []mergeProtectionRule {
		names := []map[string]any{}
		for i, c := range checks {
			if i != skip {
				names = append(names, map[string]any{"context": c.Name, "integration_id": c.AppID})
			}
		}
		raw, _ := json.Marshal([]map[string]any{
			{"type": "pull_request", "parameters": map[string]any{"required_approving_review_count": human, "require_last_push_approval": false, "required_review_thread_resolution": true}},
			{"type": "required_status_checks", "parameters": map[string]any{"strict_required_status_checks_policy": true, "required_status_checks": names}},
		})
		var result []mergeProtectionRule
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !delegatedRules(rules(-1, 0), p) || delegatedRules(rules(-1, 1), p) {
		t.Fatal("incorrect host approval policy")
	}
	for i, c := range checks {
		if delegatedRules(rules(i, 0), p) {
			t.Fatal("accepted missing", c.Name)
		}
	}
	wrong := rules(-1, 0)
	*(*wrong[1].Parameters.Checks)[4].AppID = 15368
	if delegatedRules(wrong, p) {
		t.Fatal("wrong review publisher")
	}
	target := DelegatedTarget{Profiles: p, Pull: contracts.ReviewPullIdentity{Head: headSHA}}
	runs := make([]checkRun, 4)
	for i := range runs {
		runs[i] = checkRun{ID: uint64(i + 1), Name: checks[i].Name, Status: "completed", Conclusion: "success", HeadSHA: headSHA, CompletedAt: &observedTime}
		runs[i].App.ID = checks[i].AppID
	}
	if _, err := delegatedCI(target, runs); err != nil {
		t.Fatal(err)
	}
	for i := range runs {
		missing := append([]checkRun(nil), runs[:i]...)
		missing = append(missing, runs[i+1:]...)
		if _, err := delegatedCI(target, missing); err == nil {
			t.Fatal("accepted missing result", runs[i].Name)
		}
		bad := append([]checkRun(nil), runs...)
		bad[i].Conclusion = "skipped"
		if _, err := delegatedCI(target, bad); err == nil {
			t.Fatal("skipped", i)
		}
		bad[i] = runs[i]
		bad[i].HeadSHA = baseSHA
		if _, err := delegatedCI(target, bad); err == nil {
			t.Fatal("stale", i)
		}
	}
	if _, err := delegatedCI(target, append(runs, runs[0])); err == nil {
		t.Fatal("duplicate")
	}
}

func TestDelegateOnlyNarrowFiles(t *testing.T) {
	f := delegatedFile{Name: "docs/examples/readme.md", Patch: "@@", Status: "modified", Changes: 3}
	ok := func(file delegatedFile) bool { return delegatedFiles("docs/examples", 1, []delegatedFile{file}) }
	if !ok(f) {
		t.Fatal("qualified fixture rejected")
	}
	for _, name := range []string{"docs/example/readme.md", "docs/examples/../policy.md", "docs/examples/setup.sh", ".github/workflows/ci.yml"} {
		bad := f
		bad.Name = name
		if ok(bad) {
			t.Fatal(name)
		}
	}
	f.Previous = "docs/private.md"
	if ok(f) {
		t.Fatal("rename")
	}
}

func TestDelegatedHostedReadback(t *testing.T) {
	e, pr := inputs(t)
	target := DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
		Pull:  contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA},
		Issue: 15, Submitter: contracts.GitHubReviewer{ID: 12, Login: "author"}, PublisherBotID: 99, Branch: "main", Strategy: "squash", Directory: "docs/example", Criteria: contracts.SHA256([]byte("requested change")),
		Profiles: contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42}}}
	_, summary, receipt, commit, code := hostedTestEvents(t)
	state := fmt.Sprintf(`"code_review":{"commit_sha":%q,"has_any_findings":false,"has_unresolved_findings":false,"status":"completed"},`, headSHA)
	summary.Body = strings.Replace(summary.Body, `"security_review"`, state+`"security_review"`, 1)
	expected := delegatedChecks(target.Profiles)
	var rules []map[string]any
	var runs []checkRun
	for i, c := range expected {
		rules = append(rules, map[string]any{"context": c.Name, "integration_id": c.AppID})
		if i < 4 {
			r := checkRun{ID: uint64(i + 1), HeadSHA: headSHA, Name: c.Name, Status: "completed", Conclusion: "success", CompletedAt: &observedTime}
			r.App.ID = c.AppID
			runs = append(runs, r)
		}
	}
	for _, test := range []string{
		"valid", "rocket", "new wording", "prior review", "prior alone", "duplicate code", "forged code", "edited code",
		"ambiguous revision", "unknown version", "second marker", "second revision",
		"legacy without state", "conflicting state", "findings with rocket", "missing flag",
		"no code", "no security", "changed criteria", "inline comment", "wrong author", "foreign CI", "negative checks", "ambiguous skipped", "wrong head skipped",
	} {
		t.Run(test, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation")
				}
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/main":
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, baseSHA)
				case testRepo + "/git/ref/heads/fixture/change":
					fmt.Fprintf(w, `{"ref":"refs/heads/fixture/change","object":{"sha":%q,"type":"commit"}}`, headSHA)
				case testRepo + "/rules/branches/main":
					raw, _ := json.Marshal(rules)
					fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["squash"],"required_approving_review_count":0,"require_last_push_approval":false,"required_review_thread_resolution":true}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":%s}}]`, raw)
				case testRepo + "/pulls/3":
					id, comments := 99, 0
					if test == "wrong author" {
						id++
					}
					if test == "inline comment" {
						comments++
					}
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					fmt.Fprint(w, strings.Replace(body, "{", fmt.Sprintf(`{"changed_files":1,"review_comments":%d,"user":{"id":%d,"type":"Bot"},`, comments, id), 1))
				case testRepo + "/issues/15":
					body := "requested change"
					if test == "changed criteria" {
						body = "new criteria"
					}
					fmt.Fprintf(w, `{"state":"open","number":15,"body":%q,"user":{"id":12,"type":"User","login":"author"}}`, body)
				case testRepo + "/pulls/3/reviews":
					fmt.Fprint(w, "[]")
				case testRepo + "/pulls/3/files":
					fmt.Fprint(w, `[{"filename":"docs/example/a.md","changes":2,"status":"modified","patch":"@@"}]`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					rows := append([]checkRun(nil), runs...)
					if test == "negative checks" || test == "ambiguous skipped" || test == "wrong head skipped" {
						rows[0].Conclusion = "skipped"
						rows[1].Conclusion = "failure"
						if test == "ambiguous skipped" {
							rows[2].Name = rows[0].Name
						}
						if test == "wrong head skipped" {
							rows[0].HeadSHA = newSHA
						}
					}
					if test == "foreign CI" {
						rows[0].App.ID++
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 4, "check_runs": rows})
				case testRepo + "/issues/3/timeline":
					s := summary
					switch test {
					case "legacy without state":
						s.Body = strings.Replace(s.Body, state, "", 1)
					case "conflicting state":
						stale := strings.Replace(state, headSHA, newSHA, 1)
						s.Body = strings.Replace(s.Body, state, stale+state, 1)
					case "findings with rocket":
						s.Body = strings.Replace(s.Body, "false", "true", 1)
					case "missing flag":
						s.Body = strings.Replace(s.Body, `"has_any_findings":false,`, "", 1)
					}
					events := []hostedEvent{commit, s}
					if test == "prior review" || test == "prior alone" {
						_, _, _, last, _ := hostedTestEvents(t)
						first := commit
						first.SHA = newSHA
						last.Parents[0].SHA = newSHA
						prev := code
						prev.ID = 10
						prev.URL = strings.Replace(prev.URL, "issuecomment-9", "issuecomment-10", 1)
						prev.Body = codeReceiptPrefix + "Previous.\n\n**Reviewed commit:** `" + newSHA[:10] + "`\n\n" + testAppFooter
						events = []hostedEvent{first, s, prev, last}
					}
					if test != "no security" {
						events = append(events, receipt)
					}
					if test != "no code" && test != "prior alone" {
						c := code
						switch test {
						case "rocket", "findings with rocket", "missing flag", "conflicting state":
							// #77, Connector comment 7829041380.
							c.Body = codeReceiptPrefix + "Didn't find any major issues. :rocket:\n\n**Reviewed commit:** `" + headSHA[:10] + "`\n\n" + testAppFooter
						case "new wording":
							c.Body = codeReceiptPrefix + "Review complete 🚀\n\n**Reviewed commit:** `" + headSHA + "`\n\n<details>Updated help</details>"
						case "duplicate code":
							events = append(events, c)
						case "forged code":
							c.App.ID++
						case "edited code":
							c.Updated = c.Updated.Add(1)
						case "ambiguous revision":
							c.Body = strings.Replace(c.Body, headSHA, headSHA[:11], 1)
						case "unknown version":
							c.Body = strings.Replace(c.Body, "receipt:v1", "receipt:v2", 1)
						case "second marker":
							c.Body = strings.Replace(c.Body, "</details>", summaryMarker+"</details>", 1)
						case "second revision":
							c.Body = strings.Replace(c.Body, "</details>", "**Reviewed commit:** `"+newSHA+"`</details>", 1)
						}
						events = append(events, c)
					}
					_ = json.NewEncoder(w).Encode(events)
				case testRepo + "/commits/" + headSHA[:11]:
					fmt.Fprintf(w, `{"sha":%q}`, newSHA)
				case testRepo + "/commits/" + headSHA[:10], testRepo + "/commits/" + headSHA:
					fmt.Fprintf(w, `{"sha":%q}`, headSHA)
				default:
					t.Error("unexpected path", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			var refs contracts.TrialReferences
			probe := &probe{client: server.Client(), origin: server.URL}
			digest, err := observeDelegatedReview(t.Context(), probe, target, &refs)
			hold, blocked := err.(*TrialCheckHold)
			if blocked != (test == "negative checks") {
				t.Fatal("wrong failure projection", err)
			}
			if blocked && (hold.Observation.Checks != [4]string{"1", "2"} || hold.Observation.Outcomes != [4]string{"skipped", "failed"} || digest != "") {
				t.Fatal("failure returned approval or wrong IDs", hold)
			}
			want := test == "prior review" || test == "valid" || test == "rocket" || test == "new wording"
			if want {
				original, e := observeDelegatedReview(t.Context(), probe, target, nil)
				if e != nil || original != digest || !refs.Valid() || refs.Repository != target.Repository || refs.Checks != [7]string{"1", "2", "3", "4"} {
					t.Fatal("changed proof or wrong links", original, digest, refs, e, err)
				}
			} else if refs != (contracts.TrialReferences{}) {
				t.Fatal("exported unverified links")
			}
			if (err == nil && contracts.IsDigest(digest)) != want {
				t.Fatal(digest, err)
			}
		})
	}
}
