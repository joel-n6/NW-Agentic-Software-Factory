package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestConsoleSevenCheckReadback(t *testing.T) {
	_, pr := inputs(t)
	pr.CheckName, pr.CheckAppID = "", 0
	pins := contracts.ReviewProfiles{Solo: true, Code: ReviewCheck{Name: "Codex code review", AppID: 20}, Security: ReviewCheck{Name: "Codex Security", AppID: 20}}
	target := ReviewGateTarget{Solo: true, Pull: pr, Code: pins.Code, Security: pins.Security}
	profiles := delegatedChecks(pins)
	var contexts []string
	for _, pin := range profiles {
		contexts = append(contexts, fmt.Sprintf(`{"context":%q,"integration_id":%d}`, pin.Name, pin.AppID))
	}
	ready := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
	run := func(i int, id uint64, conclusion string) string {
		pin := profiles[i]
		body := wireCheck(id, pin.AppID, "completed", conclusion, `"2026-12-02T11:59:00Z"`, ready)
		if i >= 4 {
			role := []string{"code", "security", "policy"}[i-4]
			body = strings.Replace(body, `"name":`, `"external_id":"nwaf-review-`+role+"-"+strings.Repeat("d", 64)+`","name":`, 1)
		}
		return strings.Replace(body, "review / build", pin.Name, 1)
	}
	for _, scenario := range []string{"normal", "moved", "wrong app", "rerun", "wrong head", "incomplete", "merge caller", "missing pin"} {
		t.Run(scenario, func(t *testing.T) {
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/pulls/3":
					reads++
					if scenario == "moved" && reads > 1 {
						fmt.Fprint(w, strings.ReplaceAll(ready, headSHA, newSHA))
						return
					}
					fmt.Fprint(w, ready)
				case testRepo + "/rules/branches/main":
					names := contexts
					if scenario == "missing pin" {
						names = names[1:]
					}
					fmt.Fprintf(w, `[{"type":"deletion","ruleset_id":1},{"type":"non_fast_forward","ruleset_id":1},
 {"type":"pull_request","ruleset_id":1,"parameters":{"required_approving_review_count":0,"dismiss_stale_reviews_on_push":true,"require_last_push_approval":false,"required_review_thread_resolution":true,"allowed_merge_methods":["squash"]}},
 {"type":"required_status_checks","ruleset_id":1,"parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[%s]}}]`, strings.Join(names, ","))
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":3}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					name := r.URL.Query().Get("check_name")
					for i := 4; i < 7; i++ {
						if name == profiles[i].Name {
							fmt.Fprint(w, checks(1, run(i, uint64(i+1), "success")))
							return
						}
					}
					if r.URL.RawQuery != "filter=all&per_page=100" || scenario == "merge caller" || scenario == "missing pin" {
						t.Error("unexpected inventory request", r.URL)
						return
					}
					runs := []string{run(0, 1, "success"), run(1, 2, "skipped"), run(2, 3, "failure")}
					switch scenario {
					case "wrong app":
						runs[0] = strings.Replace(runs[0], "15368", "42", 1)
					case "wrong head":
						runs[0] = strings.Replace(runs[0], headSHA, newSHA, 1)
					case "rerun":
						runs = append(runs, run(0, 8, "success"))
					case "incomplete":
						w.Header().Set("Link", `<next>; rel="next"`)
					}
					fmt.Fprint(w, checks(len(runs), runs...))
				default:
					t.Error("unexpected request", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			strategy := ""
			if scenario == "merge caller" {
				strategy = "squash"
			}
			out, err := readOpenReviews(t.Context(), target, &probe{client: server.Client(), origin: server.URL}, func() time.Time { return observedTime }, true, strategy)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "moved" {
				if out.State != "hold" || out.CI != nil || out.CodeRequired != nil || out.Policy != "unconfirmed" || out.SoloPolicy.State != "unconfirmed" || out.SoloPolicy.Evidence != "" || out.Code.Evidence != "" || out.Security.Evidence != "" {
					t.Fatalf("stale report: %+v", out)
				}
				return
			}
			if scenario == "merge caller" || scenario == "missing pin" {
				if out.CI != nil {
					t.Fatal(out.CI)
				}
				return
			}
			if out.State != "reviews_passed" || len(out.CI) != 4 {
				t.Fatalf("review readback: %+v", out)
			}
			if scenario == "incomplete" {
				for _, row := range out.CI {
					if row.State != "unconfirmed" || row.Evidence != "" {
						t.Fatal(row)
					}
				}
				return
			}
			if out.CI[1].State != "inconclusive" || out.CI[2].State != "check_failed" || out.CI[3].State != "missing" {
				t.Fatal(out.CI)
			}
			if scenario == "normal" {
				if out.CI[0].State != "check_succeeded" || out.CI[0].Evidence != "https://github.com/fixture/example/runs/1" {
					t.Fatal(out.CI)
				}
			} else if out.CI[0].State != "unconfirmed" || out.CI[0].Evidence != "" {
				t.Fatal(out.CI[0])
			}
		})
	}
}
