package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type rateLimitTransport func(*http.Request) (*http.Response, error)

func (transport rateLimitTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

type countingRateLimitBody struct {
	io.Reader
	reads *int
}

func (body countingRateLimitBody) Read(data []byte) (int, error) {
	*body.reads = *body.reads + 1
	return body.Reader.Read(data)
}

func (countingRateLimitBody) Close() error { return nil }

func TestProbeReadsSecondaryLimitBodyOnlyWhenRequested(t *testing.T) {
	const message = `{"message":"You have exceeded a secondary rate limit."}`
	for _, inspect := range []bool{false, true} {
		reads := 0
		client := &http.Client{Transport: rateLimitTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header),
				Body: countingRateLimitBody{Reader: strings.NewReader(message), reads: &reads}}, nil
		})}
		requests := probe{client: client, origin: "https://fixture.invalid", inspectRateLimitBody: inspect}
		if _, reason := requests.get(context.Background(), "/test", nil); reason != "access_or_rate_limit" {
			t.Fatalf("unexpected 403 reason: %s", reason)
		}
		if (reads != 0) != inspect || (len(requests.rateLimits) != 0) != inspect {
			t.Fatalf("body inspection mismatch: opt-in=%t reads=%d limits=%d", inspect, reads, len(requests.rateLimits))
		}
	}
}

func TestAppScopeAnonymousLimitDoesNotReadAmbiguousBody(t *testing.T) {
	reads := 0
	client := &http.Client{Transport: rateLimitTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header),
			Body: countingRateLimitBody{Reader: strings.NewReader(`{"message":"secondary rate limit"}`),
				reads: &reads}}, nil
	})}
	requests := appScopeHTTP{client: client, origin: "https://fixture.invalid"}
	_, status, reason := requests.request(context.Background(), http.MethodGet, "/test", "", "",
		http.StatusOK, nil)
	if status != http.StatusForbidden || reason != "access_or_rate_limit" || reads != 0 {
		t.Fatalf("unexpected App-scope 403: status=%d reason=%s body_reads=%d", status, reason, reads)
	}
}

const (
	testRepo = "/repos/fixture/example"
	baseSHA  = "1111111111111111111111111111111111111111"
	headSHA  = "2222222222222222222222222222222222222222"
	newSHA   = "3333333333333333333333333333333333333333"
)

var observedTime = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func inputs(t *testing.T) (contracts.Enrollment, Target) {
	t.Helper()
	e := contracts.Enrollment{SchemaVersion: contracts.Version,
		Scope:   contracts.Scope{ProjectID: "project", RepositoryID: "example", SourceID: "fixture"},
		EpochID: "epoch", IssuedAt: observedTime.Add(-time.Hour), ExpiresAt: observedTime.Add(time.Hour),
		RepositoryPath: "/fixture/repo", BaseRevision: baseSHA, TemporalAddress: "127.0.0.1:7233",
		Namespace: "default", EvidenceRoot: "/fixture/evidence", TaskQueue: contracts.ExpectedTaskQueue("/fixture/evidence")}
	digest, err := contracts.Digest(e)
	if err != nil {
		t.Fatal(err)
	}
	return e, Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: digest,
		Owner: "fixture", Repository: "example", RepositoryID: 9007199254740993, DraftNumber: 3, DraftID: 48,
		BaseBranch: "main", BaseSHA: baseSHA, HeadRepositoryID: 9007199254740993,
		HeadBranch: "fixture/change", HeadSHA: headSHA, CheckName: "review / build", CheckAppID: 20,
		Deadline: observedTime.Add(time.Minute)}
}

func wirePR() string {
	return `{"id":48,"number":3,"draft":true,"merged":false,"state":"open",
	  "base":{"ref":"main","sha":"` + baseSHA + `","repo":{"id":9007199254740993}},
	  "head":{"ref":"fixture/change","sha":"` + headSHA + `","repo":{"id":9007199254740993}}}`
}

func wireCheck(id, app uint64, status, conclusion, completion, association string) string {
	return fmt.Sprintf(`{"id":%d,"app":{"id":%d},"name":"review / build","head_sha":%q,
      "status":%q,"conclusion":%q,"completed_at":%s,"pull_requests":[%s]}`,
		id, app, headSHA, status, conclusion, completion, association)
}

type testReply struct {
	body string
	next bool
	code int
	link string
}

type wireScenario struct {
	tested                                   string
	firstPR, finalPR, repo, baseRef, headRef string
	suiteCount                               int
	pages                                    []testReply
	reviews                                  [][]testReply
}

func simulate(t *testing.T, e contracts.Enrollment, target Target, steps wireScenario, now time.Time) (Observation, error) {
	t.Helper()
	if steps.firstPR == "" {
		steps.firstPR = wirePR()
	}
	if steps.finalPR == "" {
		steps.finalPR = steps.firstPR
	}
	if steps.repo == "" {
		steps.repo = `{"id":9007199254740993,"full_name":"fixture/example"}`
	}
	if steps.baseRef == "" {
		steps.baseRef = baseSHA
	}
	if steps.headRef == "" {
		steps.headRef = headSHA
	}
	tested := steps.tested
	if tested == "" {
		tested = headSHA
	}
	var prs, reviewReads int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
			t.Errorf("unexpected outbound method/headers: %s", r.Method)
		}
		p := r.URL.Path
		switch p {
		case testRepo:
			fmt.Fprint(w, steps.repo)
		case testRepo + "/pulls/3":
			prs++
			if prs == 1 {
				fmt.Fprint(w, steps.firstPR)
			} else {
				fmt.Fprint(w, steps.finalPR)
			}
		case testRepo + "/pulls/3/reviews":
			q := r.URL.Query()
			page, _ := strconv.Atoi(q.Get("page"))
			if page == 1 {
				reviewReads++
			}
			if q.Get("per_page") != "50" || reviewReads < 1 || reviewReads > len(steps.reviews) ||
				page < 1 || page > len(steps.reviews[reviewReads-1]) {
				t.Errorf("unexpected review query: %s", r.URL.RawQuery)
				http.NotFound(w, r)
				return
			}
			reply := steps.reviews[reviewReads-1][page-1]
			if reply.link != "" {
				w.Header().Set("Link", reply.link)
			} else if reply.next {
				w.Header().Set("Link", `<https://outside.invalid/untrusted>; rel="next"`)
			}
			if reply.code != 0 {
				w.Header().Set("Location", "https://outside.invalid/untrusted")
				w.WriteHeader(reply.code)
			}
			fmt.Fprint(w, strings.ReplaceAll(reply.body, "DRAFT_ORIGIN", "http://"+r.Host+testRepo+"/pulls/3"))
		case testRepo + "/commits/" + tested + "/check-suites":
			fmt.Fprintf(w, `{"total_count":%d,"check_suites":[]}`, steps.suiteCount)
		case testRepo + "/commits/" + tested + "/check-runs":
			q := r.URL.Query()
			index, _ := strconv.Atoi(q.Get("page"))
			if q.Get("filter") != "all" || q.Get("app_id") != "20" || q.Get("check_name") != "review / build" ||
				q.Get("per_page") != "50" || index < 1 || index > len(steps.pages) {
				t.Errorf("unexpected check query: %s", r.URL.RawQuery)
				http.Error(w, "unexpected", http.StatusBadRequest)
				return
			}
			page := steps.pages[index-1]
			if page.next {
				// Treat links as pagination metadata, never as destinations.
				w.Header().Set("Link", `<https://outside.invalid/untrusted>; rel="next"`)
			}
			if page.code != 0 {
				w.Header().Set("Location", "https://outside.invalid/untrusted")
				w.WriteHeader(page.code)
			}
			fmt.Fprint(w, page.body)
		case testRepo + "/git/ref/heads/main", testRepo + "/git/ref/heads/fixture/change":
			sha := steps.baseRef
			if strings.HasSuffix(p, "fixture/change") {
				sha = steps.headRef
			}
			fmt.Fprintf(w, `{"ref":%q,"object":{"sha":%q,"type":"commit"}}`, "refs/"+strings.TrimPrefix(p, testRepo+"/git/ref/"), sha)
		default:
			t.Errorf("unexpected request path %s", p)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	client := s.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return observeDraftAt(t.Context(), e, target, client, s.URL, func() time.Time { return now }, steps.reviews != nil, tested)
}

func checks(total int, list ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, total, strings.Join(list, ","))
}

func TestObserveExactDraftWithPagedCheckRuns(t *testing.T) {
	e, plan := inputs(t)
	complete := `"2026-12-02T11:59:00Z"`
	selected := wireCheck(9007199254740995, 20, "completed", "success", complete, wirePR())
	foreign := wireCheck(9007199254740997, 21, "completed", "failure", complete, wirePR())
	got, err := simulate(t, e, plan, wireScenario{suiteCount: 2, pages: []testReply{
		{body: checks(2, foreign), next: true}, {body: checks(2, selected)},
	}}, observedTime)
	if err != nil || got.State != "check_succeeded" || got.Check == nil || got.Check.ID != 9007199254740995 ||
		got.Target != plan || got.APIRequests != 8 || got.CheckPages != 2 {
		t.Fatalf("unexpected readback %+v %v", got, err)
	}
}

func TestObserveFailsClosedOnDriftAndIncompleteAttribution(t *testing.T) {
	e, plan := inputs(t)
	done := `"2026-12-02T11:59:00Z"`
	good := wireCheck(100, 20, "completed", "success", done, wirePR())
	tests := []struct {
		name, state, reason string
		scenario            wireScenario
	}{
		{"repository changed", "blocked", "repository_identity_changed", wireScenario{repo: `{"id":99,"full_name":"fixture/example"}`}},
		{"open ready pull request", "blocked", "pull_request_open_not_draft", wireScenario{firstPR: strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)}},
		{"closed pull request", "blocked", "pull_request_closed", wireScenario{firstPR: strings.Replace(wirePR(), `"state":"open"`, `"state":"closed"`, 1)}},
		{"merged pull request", "blocked", "pull_request_merged", wireScenario{firstPR: strings.NewReplacer(`"merged":false,"state":"open"`, `"merged":true,"state":"closed"`, baseSHA, newSHA).Replace(wirePR())}},
		{"unknown merge disposition", "unconfirmed", "draft_state_unconfirmed", wireScenario{firstPR: strings.Replace(wirePR(), `"merged":false,`, "", 1)}},
		{"head drifts after reads", "blocked", "draft_head_changed", wireScenario{finalPR: strings.Replace(wirePR(), headSHA, newSHA, 1), pages: []testReply{{body: checks(1, good)}}}},
		{"base ref differs", "blocked", "draft_base_changed", wireScenario{baseRef: newSHA, pages: []testReply{{body: checks(1, good)}}}},
		{"wrong app is not that check", "missing", "expected_check_not_observed_on_head", wireScenario{pages: []testReply{{body: checks(1, wireCheck(100, 21, "completed", "success", done, wirePR()))}}}},
		{"no PR affiliation", "unconfirmed", "check_draft_attribution_unconfirmed", wireScenario{pages: []testReply{{body: checks(1, wireCheck(100, 20, "completed", "success", done, ""))}}}},
		{"another PR with same number", "blocked", "check_draft_identity_changed", wireScenario{pages: []testReply{{body: checks(1, wireCheck(100, 20, "completed", "success", done, strings.Replace(wirePR(), `"id":48`, `"id":49`, 1)))}}}},
		{"different check SHA despite exact PR association", "unconfirmed", "check_head_not_exact", wireScenario{pages: []testReply{{body: checks(1, strings.Replace(good, headSHA, newSHA, 1))}}}},
		{"different base on association", "blocked", "check_draft_identity_changed", wireScenario{pages: []testReply{{body: checks(1, wireCheck(100, 20, "completed", "success", done, strings.Replace(wirePR(), baseSHA, newSHA, 1)))}}}},
		{"older successful plus rerun", "ambiguous", "multiple_runs_for_expected_check", wireScenario{pages: []testReply{{body: checks(2, good, wireCheck(101, 20, "queued", "", "null", wirePR()))}}}},
		{"partial listing", "unconfirmed", "inconsistent_check_pages", wireScenario{pages: []testReply{{body: checks(2, good)}}}},
		{"duplicate id across pages", "unconfirmed", "inconsistent_check_pages", wireScenario{pages: []testReply{{body: checks(2, good), next: true}, {body: checks(2, good)}}}},
		{"record bound", "unsupported", "check_pagination_limit", wireScenario{pages: []testReply{{body: checks(201, good)}}}},
		{"suite bound", "unsupported", "suite_count_exceeds_bound", wireScenario{suiteCount: 1000}},
		{"login or rate limit", "unconfirmed", "access_or_rate_limit", wireScenario{pages: []testReply{{code: 403}}}},
		{"redirect", "unconfirmed", "resource_redirected", wireScenario{pages: []testReply{{code: 302}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := simulate(t, e, plan, test.scenario, observedTime)
			if err != nil || got.State != test.state || got.Reason != test.reason || got.Check != nil {
				t.Fatalf("unexpected readback %+v %v", got, err)
			}
		})
	}
}

func TestObserveKeepsKnownCheckResultsDistinct(t *testing.T) {
	e, plan := inputs(t)
	done := `"2026-12-02T11:59:00Z"`
	tests := []struct {
		name, state, status, conclusion, completion string
		expired                                     bool
	}{
		{"waiting does not prove approval", "pending", "waiting", "", "null", false},
		{"GitHub requests action", "action_required", "completed", "action_required", done, false},
		{"failure", "check_failed", "completed", "failure", done, false},
		{"check timed out", "timed_out", "completed", "timed_out", done, false},
		{"skipped", "inconclusive", "completed", "skipped", done, false},
		{"neutral", "inconclusive", "completed", "neutral", done, false},
		{"observation deadline", "timed_out", "in_progress", "", "null", true},
		{"completed in time", "check_succeeded", "completed", "success", done, true},
		{"completed after deadline", "timed_out", "completed", "success", `"2026-12-02T12:01:01Z"`, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			now := observedTime
			if test.expired {
				now = plan.Deadline.Add(time.Minute)
			}
			wire := wireCheck(100, 20, test.status, test.conclusion, test.completion, wirePR())
			got, err := simulate(t, e, plan, wireScenario{pages: []testReply{{body: checks(1, wire)}}}, now)
			if err != nil || got.State != test.state || got.Check == nil ||
				got.Check.Status != test.status || got.Check.Conclusion != test.conclusion {
				t.Fatalf("unexpected readback %+v %v", got, err)
			}
		})
	}
}

func TestObserveRefusesForeignEnrollmentAndUnsupportedForkBeforeRequests(t *testing.T) {
	e, plan := inputs(t)
	foreign := e
	foreign.Scope.RepositoryID = "other"
	if _, err := observeDraft(t.Context(), foreign, plan, nil, apiOrigin, time.Now, false); err == nil {
		t.Fatal("foreign enrollment was accepted")
	}
	plan.HeadRepositoryID++
	got, err := observeDraft(t.Context(), e, plan, nil, apiOrigin, time.Now, false)
	if err != nil || got.State != "unsupported" || got.Reason != "fork_head" || got.APIRequests != 0 {
		t.Fatalf("unexpected fork result %+v %v", got, err)
	}
}

func TestObserveGeneratedRevisionRechecksMerge(t *testing.T) {
	e, plan := inputs(t)
	pr := strings.Replace(wirePR(), "{", `{"merge_commit_sha":"`+newSHA+`",`, 1)
	run := wireCheck(7, 20, "completed", "success", `"2026-12-02T11:59:00Z"`, wirePR())
	steps := wireScenario{tested: newSHA, firstPR: pr, suiteCount: 1, pages: []testReply{{body: checks(1, strings.Replace(run, headSHA, newSHA, 1))}}}
	got, err := simulate(t, e, plan, steps, observedTime)
	if err != nil || got.State != "check_succeeded" || got.Target != plan || got.Check == nil || got.Check.HeadSHA != newSHA {
		t.Fatalf("generated revision: %+v %v", got, err)
	}
	steps.pages[0].body = checks(1, run)
	got, err = simulate(t, e, plan, steps, observedTime)
	if err != nil || got.Reason != "check_head_not_exact" || got.Check != nil {
		t.Fatalf("wrong check: %+v %v", got, err)
	}
	steps.finalPR = wirePR()
	got, err = simulate(t, e, plan, steps, observedTime)
	if err != nil || got.Reason != "draft_test_revision_changed" || got.Check != nil {
		t.Fatalf("changed merge: %+v %v", got, err)
	}
	steps.firstPR = wirePR()
	got, err = simulate(t, e, plan, steps, observedTime)
	if err != nil || got.Reason != "draft_test_revision_changed" || got.APIRequests != 2 {
		t.Fatalf("unknown merge: %+v %v", got, err)
	}
}
