package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkRepairDraftRecovery(t *testing.T, e contracts.Enrollment, target DelegatedTarget, marker string) {
	t.Helper()
	pub := TrialPublisher{Target: target, Installation: AppInstallationTarget{AppID: 37}}
	scope := pub.WriteScope()
	raw, err := RepairDraftBody(scope, marker)
	if err != nil {
		t.Fatal(err)
	}
	intent := TrialWriteIntent{TrialWriteScope: scope, Operation: "draft", Head: headSHA, RequestSHA256: contracts.SHA256(raw)}
	if _, err := RecoverRepairDraft(t.Context(), intent, marker, 99, target.Profiles, e, e.IssuedAt, nil); err == nil {
		t.Fatal("anonymous recovery")
	}
	next := strings.Repeat("3", len(headSHA))
	if _, err := RecoverRepairDraft(t.Context(), intent, marker, 99, target.Profiles, e, e.IssuedAt, &RepairAdvance{Original: target.Pull, Successor: next}); err == nil {
		t.Fatal("anonymous repair confirmation")
	}
	for _, name := range []string{"advance exact", "advance wrong parent", "advance different commit", "advance merge", "advance stale head", "advance wrong PR", "advance wrong number", "advance original changed", "advance no change", "advance quota", "advance incomplete", "advance stale PR", "advance wrong marker", "advance missing check", "exact draft", "missing check", "quota", "missing", "multiple", "partial", "wrong intent", "changed marker", "ready", "wrong actor", "old", "head moved", "second inventory changed"} {
		t.Run("lost draft/"+name, func(t *testing.T) {
			d := intent
			var advance *RepairAdvance
			want := target.Pull
			if strings.HasPrefix(name, "advance ") {
				advance = &RepairAdvance{Original: target.Pull, Successor: next}
				want.Head = next
				switch name {
				case "advance wrong PR":
					advance.Original.PullID++
				case "advance wrong number":
					advance.Original.PullNumber++
				case "advance original changed":
					advance.Original.Head = next
				case "advance no change":
					advance.Successor = headSHA
				}
			}
			if name == "wrong intent" {
				d.Operation = "pull"
			}
			lists := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || name == "wrong intent" || name == "advance original changed" || name == "advance no change" {
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case testRepo + "/pulls":
					lists++
					if r.URL.RequestURI() != testRepo+pullsForHead(scope.Repository.Owner, scope.Branch) {
						t.Error("unexpected inventory filter")
					}
					switch name {
					case "quota":
						http.Error(w, "quota", 429)
						return
					case "missing":
						fmt.Fprint(w, "[]")
						return
					case "multiple":
						fmt.Fprint(w, `[{"id":48,"number":3},{"id":50,"number":4}]`)
						return
					case "partial":
						w.Header().Set("Link", "next")
					case "second inventory changed":
						if lists > 1 {
							fmt.Fprint(w, `[{"id":50,"number":4}]`)
							return
						}
					}
					fmt.Fprint(w, `[{"id":48,"number":3}]`)
				case testRepo + "/rules/branches/" + TrialBase:
					var rules []map[string]any
					for i, c := range delegatedChecks(target.Profiles) {
						if (name == "missing check" || name == "advance missing check") && lists == 2 && i == 6 {
							break
						}
						rules = append(rules, map[string]any{"context": c.Name, "integration_id": c.AppID})
					}
					raw, _ := json.Marshal(rules)
					fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge"],"required_approving_review_count":0,"require_last_push_approval":false,"required_review_thread_resolution":true}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":%s}}]`, raw)
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/" + TrialBase:
					fmt.Fprintf(w, `{"name":%q,"protected":true,"commit":{"sha":%q}}`, TrialBase, baseSHA)
				case testRepo + "/git/ref/heads/" + scope.Branch:
					sha := want.Head
					if name == "advance stale head" && lists == 2 {
						sha = headSHA
					}
					if name == "head moved" && lists == 2 {
						sha = baseSHA
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/%s","object":{"sha":%q,"type":"commit"}}`, scope.Branch, sha)
				case testRepo + "/commits/" + next:
					sha := next
					parents := []map[string]string{{"sha": headSHA}}
					if lists == 2 {
						switch name {
						case "advance wrong parent":
							parents[0]["sha"] = baseSHA
						case "advance different commit":
							sha = headSHA
						case "advance merge":
							parents = append(parents, map[string]string{"sha": baseSHA})
						case "advance quota":
							http.Error(w, "quota", 429)
							return
						case "advance incomplete":
							w.Header().Set("Link", "next")
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"sha": sha, "parents": parents})
				case testRepo + "/pulls/3":
					body := strings.NewReplacer("fixture/change", scope.Branch, "main", TrialBase).Replace(wirePR())
					if name != "advance stale PR" || lists != 2 {
						body = strings.Replace(body, headSHA, want.Head, 1)
					}
					text, bot, at := repairMarker(marker), 99, observedTime
					switch name {
					case "ready":
						body = strings.Replace(body, `"draft":true`, `"draft":false`, 1)
					case "wrong actor":
						bot++
					case "changed marker", "advance wrong marker":
						text += " extra"
					case "old":
						at = e.IssuedAt.Add(-time.Minute)
					}
					fmt.Fprint(w, strings.Replace(body, "{", fmt.Sprintf(`{"created_at":%q,"user":{"id":%d,"type":"Bot"},"title":%q,"body":%q,`, at.Format(time.RFC3339), bot, repairTitle, text), 1))
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			now := func() time.Time { return observedTime }
			got, err := recoverRepairDraft(t.Context(), &probe{client: server.Client(), origin: server.URL, now: now}, d, marker, 99, target.Profiles, e, e.IssuedAt, advance, now)
			if name == "exact draft" || name == "advance exact" {
				if err != nil || got != want || lists != 2 {
					t.Fatalf("recovery: %v %v", got, err)
				}
			} else if err == nil || got != (contracts.ReviewPullIdentity{}) {
				t.Fatal("accepted ambiguous publication")
			}
		})
	}
}
