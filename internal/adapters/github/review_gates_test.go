package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReviewGateReadbackRequiresTwoExactAttributedPasses(t *testing.T) {
	for _, c := range []struct {
		name, security, report, code, expectedSecurity string
		staleHead                                      bool
	}{
		{"both pass", "success", "reviews_passed", "check_succeeded", "check_succeeded", false},
		{"security failed", "failure", "hold", "check_succeeded", "check_failed", false},
		{"security skipped", "skipped", "hold", "check_succeeded", "inconclusive", false},
		{"untrusted security producer", "foreign", "hold", "check_succeeded", "missing", false},
		{"old security revision", "old", "hold", "check_succeeded", "unconfirmed", false},
		{"code rerun on same revision", "rerun", "hold", "unconfirmed", "check_succeeded", false},
		{"new push during lookup", "success", "hold", "unconfirmed", "unconfirmed", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, pr := inputs(t)
			pr.CheckName, pr.CheckAppID = "", 0
			target := ReviewGateTarget{SchemaVersion: e.SchemaVersion, Pull: pr,
				Code: ReviewCheck{AppID: 20, Name: "Review code"}, Security: ReviewCheck{AppID: 21, Name: "Review security"}}
			reads, codeReads := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/pulls/3":
					reads++
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					if reads > 1 && c.staleHead {
						body = strings.ReplaceAll(body, headSHA, newSHA)
					}
					fmt.Fprint(w, body)
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":2}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					name := r.URL.Query().Get("check_name")
					id, app, conclusion := uint64(1), target.Code.AppID, "success"
					if name == target.Security.Name {
						id, app, conclusion = 2, target.Security.AppID, c.security
						switch c.security {
						case "foreign":
							app, conclusion = 22, "success"
						case "old", "rerun":
							conclusion = "success"
						}
					} else {
						codeReads++
						if c.security == "rerun" && codeReads == 2 {
							id, conclusion = 3, "failure"
						}
					}
					run := wireCheck(id, app, "completed", conclusion, `"2026-12-02T11:59:00Z"`, wirePR())
					run = strings.Replace(run, "review / build", name, 1)
					if name == target.Security.Name && c.security == "old" {
						run = strings.Replace(run, headSHA, newSHA, 1)
					}
					fmt.Fprint(w, checks(1, run))
				default:
					t.Errorf("unexpected review read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			out, err := observeReviewGates(t.Context(), e, target, p, func() time.Time { return observedTime })
			if err != nil || out.State != c.report || out.Code.State != c.code || out.Security.State != c.expectedSecurity {
				t.Fatalf("unexpected review report: %+v, %v", out, err)
			}
			if out.State == "reviews_passed" && (out.Code.Evidence == "" || out.Security.Evidence == "" ||
				out.Code.Evidence == out.Security.Evidence) {
				t.Fatal("the two review results have no individual attribution")
			}
			if c.staleHead && (out.Reason != "draft_head_changed" || out.Code.Check != nil || out.Security.Check != nil) {
				t.Fatal("stale evidence survived the changed head")
			}
		})
	}
}

func TestReviewGateRejectsGeneralCIAndDuplicateReviewerIdentity(t *testing.T) {
	e, pr := inputs(t)
	pr.CheckName, pr.CheckAppID = "", 0
	for _, security := range []ReviewCheck{
		{AppID: 15368, Name: "Go checks"},
		{AppID: 57789, Name: "CodeQL"},
		{AppID: 20, Name: "Review code"},
	} {
		target := ReviewGateTarget{SchemaVersion: e.SchemaVersion, Pull: pr,
			Code: ReviewCheck{AppID: 20, Name: "Review code"}, Security: security}
		if err := target.validate(e); err == nil {
			t.Fatalf("wrong review source accepted: %+v", security)
		}
	}
}
