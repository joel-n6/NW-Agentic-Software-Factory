package github

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	fixtureActionsRun   = testRepo + "/actions/runs/505"
	fixtureActionsJobs  = fixtureActionsRun + "/attempts/2/jobs"
	fixtureActionsCheck = testRepo + "/check-runs/303"
	fixtureActionsPR    = testRepo + "/pulls/3"
)

type workflowAPIFixture struct {
	rateLimitedPath                                      string
	repository, pull, nextPull, run, nextRun, job, check map[string]any
	jobs, nextJobs                                       []map[string]any
	jobCount                                             int
	jobLink                                              string
	redirect                                             string
	checkFailureStatus                                   int
	checkFailureHeaders                                  http.Header
}

func newWorkflowAPIFixture(t *testing.T, target Target, event string) workflowAPIFixture {
	t.Helper()
	repository := map[string]any{"id": target.RepositoryID, "full_name": "fixture/example"}
	var pr map[string]any
	if err := json.Unmarshal([]byte(wirePR()), &pr); err != nil {
		t.Fatal(err)
	}
	// Preserve opaque repository IDs above the IEEE 754 exact integer bound.
	for _, side := range []string{"base", "head"} {
		pr[side].(map[string]any)["repo"] = map[string]any{"id": target.RepositoryID, "name": "example"}
	}
	pr["merge_commit_sha"] = newSHA
	associations := []map[string]any{}
	if event == "pull_request" {
		associations = append(associations, pr)
	}
	started := observedTime.Add(-2 * time.Minute)
	done := observedTime.Add(-time.Minute)
	run := map[string]any{
		"id": 505, "workflow_id": 111, "path": ".github/workflows/factory-fixture.yml",
		"name": "Factory fixture", "run_attempt": 2, "event": event,
		"repository": repository, "head_repository": repository,
		"head_branch": target.HeadBranch, "head_sha": target.HeadSHA,
		"pull_requests": associations, "check_suite_id": 901,
		"status": "completed", "conclusion": "success", "run_started_at": started, "updated_at": done,
	}
	job := map[string]any{
		"id": 303, "run_id": 505, "run_attempt": 2, "name": target.CheckName,
		"head_branch": target.HeadBranch, "head_sha": target.HeadSHA,
		"check_run_url": apiOrigin + fixtureActionsCheck,
		"runner_id":     1000015214, "runner_name": "GitHub Actions 1000015214",
		"runner_group_id": 0, "runner_group_name": "GitHub Actions", "labels": []string{"ubuntu-24.04"},
		"status": "completed", "conclusion": "success", "started_at": started, "completed_at": done,
		"steps": []any{map[string]any{"name": "untrusted fixture step"}},
	}
	check := map[string]any{
		"id": 303, "name": target.CheckName, "head_sha": target.HeadSHA, "pull_requests": associations,
		"app": map[string]any{"id": target.CheckAppID}, "check_suite": map[string]any{"id": 901},
		"status": "completed", "conclusion": "success", "started_at": started, "completed_at": done,
		"output": map[string]any{"title": "untrusted fixture check summary"},
	}
	return workflowAPIFixture{repository: repository, pull: pr, run: run, job: job, check: check,
		jobs: []map[string]any{job}, jobCount: 1}
}

func simulateWorkflow(t *testing.T, event string, change func(*workflowAPIFixture)) (WorkflowObservation, error) {
	t.Helper()
	e, target := inputs(t)
	if event == "push" {
		target.DraftID, target.DraftNumber = 0, 0
	}
	pin := WorkflowRunTarget{WorkflowID: 111, WorkflowPath: ".github/workflows/factory-fixture.yml",
		Event: event, RunID: 505, Attempt: 2, RunnerLabel: "ubuntu-24.04"}
	fixture := newWorkflowAPIFixture(t, target, event)
	if change != nil {
		change(&fixture)
	}
	var requests, runReads, pullReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-GitHub-Api-Version") != apiVersion {
			t.Errorf("workflow readback sent unexpected method or headers")
		}
		if r.URL.Path == fixture.redirect {
			w.Header().Set("Location", "/must-not-follow")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path == fixture.rateLimitedPath {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var body any
		switch r.URL.Path {
		case testRepo:
			body = fixture.repository
		case fixtureActionsRun:
			body = fixture.run
			if runReads.Add(1) > 1 && fixture.nextRun != nil {
				body = fixture.nextRun
			}
		case fixtureActionsPR:
			body = fixture.pull
			if pullReads.Add(1) > 1 && fixture.nextPull != nil {
				body = fixture.nextPull
			}
		case fixtureActionsJobs:
			query := r.URL.Query()
			page := query.Get("page")
			if query.Get("per_page") != "50" || page != "1" && (page != "2" || fixture.nextJobs == nil) {
				t.Errorf("unexpected workflow jobs query %s", r.URL.RawQuery)
			}
			if page == "1" && fixture.jobLink != "" {
				w.Header().Set("Link", fixture.jobLink)
			}
			jobs := fixture.jobs
			if page == "2" {
				jobs = fixture.nextJobs
			}
			body = map[string]any{"total_count": fixture.jobCount, "jobs": jobs}
		case fixtureActionsCheck:
			if fixture.checkFailureStatus != 0 {
				for key, values := range fixture.checkFailureHeaders {
					for _, value := range values {
						w.Header().Add(key, value)
					}
				}
				w.WriteHeader(fixture.checkFailureStatus)
				return
			}
			body = fixture.check
		case testRepo + "/git/ref/heads/main":
			body = json.RawMessage(wireRef("main", baseSHA))
		case testRepo + "/git/ref/heads/fixture/change":
			body = json.RawMessage(wireRef("fixture/change", headSHA))
		default:
			t.Errorf("unexpected workflow readback %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("write fixture: %v", err)
		}
	}))
	defer server.Close()
	client := anonymousClient()
	defer client.CloseIdleConnections()
	got, err := observeWorkflow(t.Context(), e, target, pin, client, server.URL, func() time.Time { return observedTime })
	if err == nil && int(requests.Load()) != got.APIRequests {
		t.Fatalf("result counted %d API requests, server saw %d", got.APIRequests, requests.Load())
	}
	return got, err
}

func TestObserveWorkflowBindsEventAttemptAndCheck(t *testing.T) {
	for _, event := range []string{"push", "pull_request"} {
		t.Run(event, func(t *testing.T) {
			got, err := simulateWorkflow(t, event, nil)
			if err != nil || got.State != "success" || got.Reason != "workflow_job_check_succeeded" ||
				got.Run == nil || got.Run.CheckSuiteID != 901 || got.Job == nil || got.Job.RunnerLabel != "ubuntu-24.04" ||
				got.Check == nil || got.Check.ID != 303 ||
				got.Check.HeadSHA != headSHA || got.Check.AppID != 20 {
				t.Fatalf("workflow run did not establish exact check: %+v, %v", got, err)
			}
			data, err := json.Marshal(got)
			if err != nil || strings.Contains(string(data), "untrusted") || strings.Contains(string(data), "check_run_url") {
				t.Fatalf("workflow receipt retained remote content: %s, %v", data, err)
			}
		})
	}
}

func TestObserveWorkflowPreservesRateLimitRetryTime(t *testing.T) {
	reset := observedTime.Add(time.Hour).Truncate(time.Second)
	for _, tc := range []struct {
		name    string
		status  int
		headers http.Header
		want    time.Time
	}{
		{"primary quota", http.StatusForbidden, http.Header{
			"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)},
		}, reset},
		{"secondary throttle", http.StatusTooManyRequests, http.Header{"Retry-After": {"45"}}, observedTime.Add(45 * time.Second)},
		{"access denied without hint", http.StatusForbidden, nil, time.Time{}},
	} {
		// PR events also confirm the pull before the job and check reads.
		for event, reads := range map[string]int{"push": 4, "pull_request": 5} {
			t.Run(event+"/"+tc.name, func(t *testing.T) {
				got, err := simulateWorkflow(t, event, func(f *workflowAPIFixture) {
					f.checkFailureStatus, f.checkFailureHeaders = tc.status, tc.headers
				})
				if err != nil || got.State != "unconfirmed" || got.Reason != "access_or_rate_limit" ||
					got.Check != nil || got.APIRequests != reads || !got.RetryAt.Equal(tc.want) {
					t.Fatalf("workflow retry receipt = %+v, %v", got, err)
				}
			})
		}

	}
}

func TestObserveWorkflowRequiresCorroboratedGeneratedMergeCommit(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"corroborated", "success"},
		{"wrong-merge-sha", "unconfirmed"},
		{"closed-pr-final-merge", "unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
				for _, entry := range []map[string]any{f.run, f.job, f.check} {
					entry["head_sha"] = newSHA
				}
				switch tc.name {
				case "wrong-merge-sha":
					f.pull["merge_commit_sha"] = headSHA
				case "closed-pr-final-merge":
					f.pull["state"], f.pull["merged"], f.pull["draft"] = "closed", true, false
				}
			})
			if err != nil || got.State != tc.want {
				t.Fatalf("generated merge result %+v, %v", got, err)
			}
			if tc.want == "success" && (got.Check == nil || got.Check.HeadSHA != newSHA || got.Target.HeadSHA != headSHA) {
				t.Fatalf("receipt lost generated merge or enrolled head identity: %+v", got)
			}
		})
	}
}

func TestObserveWorkflowRefusesCurrentPullChangesDespiteExactRunAndCheck(t *testing.T) {
	for _, test := range []struct {
		name    string
		field   string
		recheck bool
	}{
		{name: "moved head before observation", field: "head"},
		{name: "moved base while checking job", field: "base", recheck: true},
		{name: "closed while checking job", field: "state", recheck: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
				current := maps.Clone(f.pull)
				// Leave the run and check associations on the original PR.
				if test.field == "state" {
					current["state"] = "closed"
				} else {
					side := maps.Clone(f.pull[test.field].(map[string]any))
					side["sha"] = newSHA
					current[test.field] = side
				}
				if test.recheck {
					f.nextPull = current
				} else {
					f.pull = current
				}
			})
			if err != nil || got.State != "unconfirmed" || got.Reason != "workflow_pull_request_not_current" || got.Check != nil {
				t.Fatalf("stale workflow was accepted: %+v, %v", got, err)
			}
		})
	}
}

func TestObserveWorkflowRefusesMisattributedOrIncompleteEvidence(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		change func(*workflowAPIFixture)
	}{
		{"push cannot satisfy a PR", "workflow_run_identity_changed", func(f *workflowAPIFixture) { f.run["event"] = "push" }},
		{"workflow path", "workflow_run_identity_changed", func(f *workflowAPIFixture) { f.run["path"] = ".github/workflows/other.yml" }},
		{"foreign head repository", "workflow_run_identity_changed", func(f *workflowAPIFixture) {
			f.run["head_repository"] = map[string]any{"id": 999, "full_name": "fixture/example"}
		}},
		{"missing PR association", "workflow_run_pull_request_not_exact", func(f *workflowAPIFixture) { f.run["pull_requests"] = []any{} }},
		{"multiple possible initiating PRs", "workflow_run_pull_request_not_exact", func(f *workflowAPIFixture) {
			other := map[string]any{"id": 49, "number": 4, "base": f.pull["base"], "head": f.pull["head"]}
			f.run["pull_requests"] = []map[string]any{f.pull, other}
		}},
		{"foreign draft in check", "check_pull_request_not_exact", func(f *workflowAPIFixture) {
			wrong := map[string]any{"id": 999, "number": 3, "base": f.pull["base"], "head": f.pull["head"]}
			f.check["pull_requests"] = []map[string]any{wrong}
		}},
		{"wrong attempt job", "job_identity_changed", func(f *workflowAPIFixture) { f.job["run_attempt"] = 1 }},
		{"wrong job revision", "job_identity_changed", func(f *workflowAPIFixture) { f.job["head_sha"] = newSHA }},
		{"stale check revision", "check_identity_changed", func(f *workflowAPIFixture) { f.check["head_sha"] = newSHA }},
		{"wrong check app", "check_identity_changed", func(f *workflowAPIFixture) { f.check["app"] = map[string]any{"id": 21} }},
		{"wrong check suite", "check_identity_changed", func(f *workflowAPIFixture) { f.check["check_suite"] = map[string]any{"id": 999} }},
		{"wrong check ID", "check_identity_changed", func(f *workflowAPIFixture) { f.check["id"] = 999 }},
		{"untrusted check URL", "job_check_url_not_exact", func(f *workflowAPIFixture) { f.job["check_run_url"] = "https://outside.invalid/" }},
		{"incomplete jobs inventory", "inconsistent_job_pages", func(f *workflowAPIFixture) { f.jobCount = 2 }},
		{"ambiguous job", "multiple_expected_jobs", func(f *workflowAPIFixture) {
			other := map[string]any{}
			for key, value := range f.job {
				other[key] = value
			}
			other["id"] = 304
			f.jobs, f.jobCount = append(f.jobs, other), 2
		}},
		{"excess next page", "inconsistent_job_pages", func(f *workflowAPIFixture) {
			f.jobLink = `<https://outside.invalid/untrusted>; rel="next"`
		}},
		{"unconfirmed hosted runner", "job_runner_not_exact", func(f *workflowAPIFixture) { delete(f.job, "runner_group_id") }},
		{"self-hosted runner", "job_runner_not_exact", func(f *workflowAPIFixture) {
			f.job["runner_group_id"], f.job["runner_group_name"] = 2, "Default"
		}},
		{"superseded attempt", "workflow_run_attempt_changed", func(f *workflowAPIFixture) {
			f.nextRun = map[string]any{}
			for key, value := range f.run {
				f.nextRun[key] = value
			}
			f.nextRun["run_attempt"] = 3
		}},
		{"redirect", "resource_redirected", func(f *workflowAPIFixture) { f.redirect = fixtureActionsRun }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := simulateWorkflow(t, "pull_request", tc.change)
			if err != nil || got.Reason != tc.reason || got.State == "success" {
				t.Fatalf("workflow evidence was admitted or left unexplained: %+v, %v", got, err)
			}
		})
	}
}

func TestObserveWorkflowConstructsItsOwnContinuationURL(t *testing.T) {
	got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
		f.jobs = []map[string]any{{"id": 304, "name": "unrelated"}}
		f.nextJobs = []map[string]any{f.job}
		f.jobCount = 2
		f.jobLink = `<https://outside.invalid/untrusted>; rel="next"`
	})
	if err != nil || got.State != "success" || got.JobPages != 2 || got.Job == nil || got.Job.ID != 303 {
		t.Fatalf("unexpected paged workflow observation: %+v, %v", got, err)
	}
}

func TestObserveWorkflowDistinguishesPendingAndTerminalConclusions(t *testing.T) {
	for _, tc := range []struct {
		status, conclusion, want string
	}{
		{"waiting", "", "pending"},
		{"completed", "failure", "failed"},
		{"completed", "skipped", "inconclusive"},
		{"completed", "action_required", "action_required"},
		{"completed", "timed_out", "timed_out"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
				for _, entry := range []map[string]any{f.run, f.job, f.check} {
					entry["status"], entry["conclusion"] = tc.status, tc.conclusion
				}
				if tc.status == "waiting" {
					f.job["completed_at"], f.check["completed_at"] = nil, nil
				}
				if tc.conclusion == "skipped" || tc.conclusion == "action_required" {
					f.job["runner_id"], f.job["runner_name"] = 0, ""
					f.job["runner_group_id"], f.job["runner_group_name"] = nil, ""
				}
			})
			if err != nil || got.State != tc.want {
				t.Fatalf("unexpected workflow classification: %+v, %v", got, err)
			}
		})
	}
}

func TestObserveWorkflowReportsRateLimitWithoutRetrying(t *testing.T) {
	got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
		f.rateLimitedPath = fixtureActionsJobs
	})
	if err != nil || got.State != "unconfirmed" || got.Reason != "access_or_rate_limit" ||
		!got.RetryAt.Equal(observedTime.Add(time.Minute)) || got.APIRequests != 4 || got.Check != nil {
		t.Fatalf("workflow readback did not hold at the rate limit: %+v, %v", got, err)
	}
}

func TestObserveWorkflowPreservesMixedTerminalEvidence(t *testing.T) {
	for _, tc := range []struct {
		runConclusion, jobConclusion, want string
	}{
		{"success", "skipped", "inconclusive"},
		{"failure", "success", "failed"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			got, err := simulateWorkflow(t, "pull_request", func(f *workflowAPIFixture) {
				f.run["conclusion"] = tc.runConclusion
				f.job["conclusion"], f.check["conclusion"] = tc.jobConclusion, tc.jobConclusion
				if tc.jobConclusion == "skipped" {
					f.job["runner_id"], f.job["runner_group_id"] = nil, nil
					f.job["runner_name"], f.job["runner_group_name"] = nil, nil
				}
				unrelated := map[string]any{"id": 304, "name": "another workflow job"}
				f.jobs, f.jobCount = append(f.jobs, unrelated), 2
			})
			if err != nil || got.State != tc.want || got.Run == nil || got.Run.Conclusion != tc.runConclusion ||
				got.Job == nil || got.Job.Conclusion != tc.jobConclusion || got.Check == nil || got.Check.Conclusion != tc.jobConclusion {
				t.Fatalf("mixed workflow result lost the observed run, job or check outcome: %+v, %v", got, err)
			}
		})
	}
}

func TestDraftWorkflowPair(t *testing.T) {
	e, target := inputs(t)
	target.HeadBranch = "factory-fixture/change"
	target.CheckName, target.CheckAppID = fixtureDraftCheck, fixtureCheckAppID
	pushTarget := target
	pushTarget.DraftNumber, pushTarget.DraftID = 0, 0
	pushTarget.CheckName = "Factory fixture push"
	p := newWorkflowAPIFixture(t, pushTarget, "push")
	q := newWorkflowAPIFixture(t, target, "pull_request")
	q.pull["head"].(map[string]any)["ref"] = target.HeadBranch
	p.run["id"], p.job["run_id"] = 506, 506
	p.run["check_suite_id"] = 902
	p.check["check_suite"] = map[string]any{"id": 902}
	p.job["id"], p.check["id"] = 304, 304
	p.job["check_run_url"] = apiOrigin + testRepo + "/check-runs/304"
	q.run["head_sha"], q.job["head_sha"], q.check["head_sha"] = newSHA, newSHA, newSHA
	pin := WorkflowRunTarget{WorkflowID: 111, WorkflowPath: ".github/workflows/factory-fixture.yml", Event: "pull_request", RunID: 505, Attempt: 2, RunnerLabel: "ubuntu-24.04"}
	pair := DraftWorkflowPair{Push: pin, Pull: pin}
	pair.Push.RunID, pair.Push.Event = 506, "push"
	jobs := func(f workflowAPIFixture) any { return map[string]any{"total_count": f.jobCount, "jobs": f.jobs} }
	bodies := map[string]any{
		testRepo: q.repository, fixtureActionsPR: q.pull, fixtureActionsRun: q.run, fixtureActionsJobs: jobs(q), fixtureActionsCheck: q.check,
		testRepo + "/actions/runs/506": p.run, testRepo + "/actions/runs/506/attempts/2/jobs": jobs(p), testRepo + "/check-runs/304": p.check,
		testRepo + "/rules/branches/main": json.RawMessage(stagedTestReplies()[testRepo+"/rules/branches/main?per_page=100"].body),
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		value, ok := bodies[r.URL.Path]
		if !ok || r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(value); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	inspect := func(pins DraftWorkflowPair) (DraftWorkflowReport, error) {
		return observeDraftWorkflows(t.Context(), e, target, pins, server.Client(), server.URL, func() time.Time { return observedTime })
	}
	for _, edit := range []func(*DraftWorkflowPair){
		func(v *DraftWorkflowPair) { v.Push.RunID = v.Pull.RunID },
		func(v *DraftWorkflowPair) { v.Pull.Event = "push" },
		func(v *DraftWorkflowPair) { v.Pull.WorkflowID++ },
		func(v *DraftWorkflowPair) { v.Push.RunnerLabel = "self-hosted" },
		func(v *DraftWorkflowPair) { v.Pull.Attempt = 0 },
	} {
		v := pair
		edit(&v)
		if _, err := inspect(v); err == nil || calls.Load() != 0 {
			t.Fatal("invalid pair reached remote")
		}
	}
	got, err := inspect(pair)
	if err != nil || got.Push.State != "success" || got.Pull.State != "success" || got.Push.Run.HeadSHA != target.HeadSHA || got.Pull.Run.HeadSHA != newSHA || got.Base.PinnedCheckRequired == nil || !*got.Base.PinnedCheckRequired {
		t.Fatalf("pair failed: push %s %s pull %s %s rules %+v error %v", got.Push.State, got.Push.Reason, got.Pull.State, got.Pull.Reason, got.Base, err)
	}
}
