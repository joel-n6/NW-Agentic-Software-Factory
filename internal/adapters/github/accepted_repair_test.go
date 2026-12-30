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

// Reuse the observer's actual issue, PR, commits, trees and blobs. Supply
// independent read-only GitHub responses for the review service.
func checkAcceptedRepairReview(t *testing.T, base DelegatedTarget, observer http.Handler, pin, report string, count int, middle string) {
	t.Helper()
	base.Profiles = contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42}}
	checks := delegatedChecks(base.Profiles)
	var rules []map[string]any
	for _, c := range checks {
		rules = append(rules, map[string]any{"context": c.Name, "integration_id": c.AppID})
	}
	event, summary, security, commit, code := hostedTestEvents(t)
	state := fmt.Sprintf(`"code_review":{"commit_sha":%q,"has_any_findings":false,"has_unresolved_findings":false,"status":"completed"},`, headSHA)
	summary.Body = strings.Replace(summary.Body, `"security_review"`, state+`"security_review"`, 1)
	body := strings.NewReplacer("fixture/change", trialBranch(base.Issue), "main", TrialBase, `"draft":true`, `"draft":false`).Replace(wirePR())
	body = strings.Replace(body, "{", fmt.Sprintf(`{"node_id":"PR_test","title":%q,"body":%q,`, repairTitle, repairMarker(report)), 1)
	var link pull
	if err := json.Unmarshal([]byte(body), &link); err != nil {
		t.Fatal(err)
	}
	var events []readyEvent
	if count == 2 {
		_, _, _, first, _ := hostedTestEvents(t)
		first.SHA = middle
		commit.Parents[0].SHA = middle
		events = append(events, readyEvent{hostedEvent: first})
	}
	mark := readyEvent{hostedEvent: hostedEvent{ID: 400, Event: "ready_for_review", Created: observedTime}, Actor: appAccount{ID: 99, Type: "Bot"}}
	events = append(events, readyEvent{hostedEvent: commit}, mark, readyEvent{hostedEvent: summary}, readyEvent{hostedEvent: security}, readyEvent{hostedEvent: code})
	decision := func(proof string) (string, error) { return contracts.SHA256([]byte("signed policy " + proof)), nil }
	var stable string
	run := func(t *testing.T, name string) {
		t.Helper()
		target := base
		target.Repair = &AcceptedRepair{Task: pin, Report: report, Epoch: "epoch", IssuedAt: observedTime.Add(-time.Hour), ExpiresAt: observedTime.Add(time.Hour), Publisher: AppInstallationTarget{AppID: 37}, Check: checks[0], StatementFor: decision}
		timeline := append([]readyEvent(nil), events...)
		n := len(timeline)
		rows := 4
		switch name {
		case "code published", "wrong PR", "missing code check", "old decision", "wrong producer", "service failure":
			rows = 5
		case "requested published":
			rows = 5
			c, s := event(37, codeRequest), event(38, securityRequest)
			for _, v := range []*hostedEvent{&c, &s} {
				v.App.ID = 37
				v.User.ID = 99
			}
			timeline = append(timeline[:n-3:n-3], readyEvent{hostedEvent: c}, readyEvent{hostedEvent: s}, timeline[n-3], timeline[n-2], timeline[n-1])
		case "two published", "out of order":
			rows = 6
		case "three published":
			rows = 7
		case "missing signature scope":
			target.Repair = nil
		case "other report":
			target.Repair.Report = contracts.SHA256([]byte("other"))
		case "expired":
			target.Repair.ExpiresAt = observedTime
		case "wrong task":
			target.Repair.Task = report
		case "same writer":
			target.Repair.Publisher.AppID = 42
		case "no code":
			timeline = timeline[:n-1]
		case "no security":
			timeline = append(timeline[:n-2], timeline[n-1])
		case "wrong ready actor":
			timeline[n-4].Actor.ID++
		case "foreign comment":
			timeline = append(timeline, readyEvent{hostedEvent: hostedEvent{Event: "commented"}})
		case "old code":
			timeline[n-1].Body = strings.ReplaceAll(code.Body, headSHA, middle)
		case "stale security":
			timeline[n-2].Body = strings.ReplaceAll(security.Body, headSHA[:10], middle[:10])
		}
		digest, _ := decision(stable)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Error("unexpected write")
			}
			switch r.URL.Path {
			case testRepo + "/rules/branches/" + TrialBase:
				required := rules
				if name == "missing rule" {
					required = rules[:6]
				}
				raw, _ := json.Marshal(required)
				fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["merge"],"required_approving_review_count":0,"require_last_push_approval":false,"required_review_thread_resolution":true}},{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":%s}}]`, raw)
			case testRepo + "/pulls/3":
				fmt.Fprint(w, strings.Replace(body, "{", fmt.Sprintf(`{"commits":%d,"changed_files":1,"review_comments":0,"user":{"id":99,"type":"Bot"},`, count), 1))
			case testRepo + "/pulls/3/reviews":
				fmt.Fprint(w, "[]")
			case testRepo + "/pulls/3/files":
				path := contracts.RepairTrialFile
				if name == "other file" {
					path = "docs/trials/other.py"
				}
				fmt.Fprintf(w, `[{"filename":%q,"changes":2,"status":"modified","patch":"@@"}]`, path)
			case testRepo + "/issues/3/timeline":
				_ = json.NewEncoder(w).Encode(timeline)
			case testRepo + "/commits/" + headSHA[:10]:
				fmt.Fprintf(w, `{"sha":%q}`, headSHA)
			case testRepo + "/commits/" + headSHA + "/check-runs":
				var runs []checkRun
				for i, c := range checks[:rows] {
					v := checkRun{ID: uint64(i + 1), Name: c.Name, HeadSHA: headSHA, Status: "completed", Conclusion: "success", CompletedAt: &observedTime, PullRequests: []pull{link}}
					v.App.ID = c.AppID
					if i >= 4 {
						v.ExternalID = "nwaf-review-" + []string{"code", "security", "policy"}[i-4] + "-" + digest
					}
					runs = append(runs, v)
				}
				switch name {
				case "old decision":
					runs[4].ExternalID = "nwaf-review-code-" + report
				case "wrong producer":
					runs[4].App.ID++
				case "service failure":
					runs[4].Conclusion = "failure"
				case "wrong PR":
					runs[4].PullRequests = nil
				case "out of order":
					later := observedTime.Add(time.Second)
					runs[4].CompletedAt = &later
				case "missing code check":
					runs[4].Name = checks[5].Name
					runs[4].ExternalID = "nwaf-review-security-" + digest
				case "unlinked CI":
					runs[0].PullRequests = nil
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"check_runs": runs, "total_count": len(runs)})
			default:
				observer.ServeHTTP(w, r)
			}
		}))
		defer server.Close()
		probe := &probe{origin: server.URL, client: server.Client(), now: func() time.Time { return observedTime.Add(2 * time.Second) }}
		state, err := observeRepairReview(t.Context(), probe, target)
		proof, refs := state.Proof, state.References
		if name == "missing signature scope" {
			if _, err := observeDelegatedReview(t.Context(), probe, target, nil); err == nil {
				t.Fatal("ordinary path accepted Python")
			}
		}
		if name == "valid" || strings.HasSuffix(name, " published") {
			if err != nil || !refs.Valid() || !contracts.IsDigest(proof) || stable != "" && proof != stable {
				t.Fatal("expected stable proof", proof, err)
			}
			if name == "requested published" && (state.Ready.CodeRequest != 37 || state.Ready.SecurityRequest != 38 || state.CodeAt.IsZero() || state.SecurityAt.IsZero()) {
				t.Fatal("missing authenticated request evidence")
			}
			if state.Ready.Event != 400 || !contracts.IsDigest(state.CI) {
				t.Fatal("missing ready or CI evidence")
			}
			for i, c := range state.Published {
				if (i+4 < rows) != (c.ID != 0) || c.ID != 0 && c.ID != uint64(i+5) {
					t.Fatal("wrong service prefix", state.Published)
				}
			}
			if name != "requested published" {
				checkRepairMergeFixture(t, target, probe, state, report, rows == 7)
			}
			if name == "valid" {
				if state.First != events[0].SHA || !state.CodeAt.IsZero() || !state.SecurityAt.IsZero() {
					t.Fatal("wrong original commit or unexpected request")
				}
				stable = proof
			}
		} else if err == nil || state != (RepairReviewState{}) {
			t.Fatal("unverified evidence", proof, refs, err)
		}
	}
	// Always establish the baseline, including for individually selected subtests.
	run(t, "valid")
	for _, name := range []string{"requested published", "wrong PR", "missing code check", "out of order", "code published", "two published", "three published", "old decision", "wrong producer", "service failure", "missing signature scope", "other report", "expired", "wrong task", "same writer", "no code", "no security", "wrong ready actor", "unlinked CI", "other file", "missing rule", "foreign comment", "old code", "stale security"} {
		t.Run(name, func(t *testing.T) { run(t, name) })
	}
}
