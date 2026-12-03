package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReconcileDraftUsesExactReturnedIDs(t *testing.T) {
	t.Setenv("GH_TOKEN", "synthetic must not be forwarded")
	t.Setenv("GITHUB_TOKEN", "synthetic must not be forwarded")
	enrollment, target := inputs(t)
	const draftID = 9007199254740995
	const botID = 9007199254740997
	const repo = `{"id":9007199254740993,"full_name":"fixture/example"}`
	const foreignID = `{"id":9007199254740994,"full_name":"fixture/example"}`
	const foreignName = `{"id":9007199254740993,"full_name":"fixture/replacement"}`
	const baseRef = testRepo + "/git/ref/heads/main"
	const headRef = testRepo + "/git/ref/heads/fixture/change"
	const detailPath = testRepo + "/pulls/3"
	target.DraftID, target.DraftNumber = 0, 0
	marker := contracts.SHA256([]byte("fixture opaque publication marker"))
	intent := DraftIntent{SchemaVersion: contracts.Version, Target: target, AppBotID: botID, Marker: marker}
	binding, _ := contracts.Digest(intent)
	body := "Synthetic draft\n\n<!-- factory-draft-intent: " + marker + " -->\n"
	exact := strings.Replace(wirePR(), `"id":48`, fmt.Sprintf(`"id":%d`, draftID), 1)
	exact = strings.TrimSuffix(exact, "}") + fmt.Sprintf(`,"user":{"id":%d,"type":"Bot"},"body":%q}`, botID, body)
	list := fmt.Sprintf(`[{"number":3,"id":%d}]`, draftID)
	listPartial := []string{testRepo, testRepo + "/pulls", baseRef, headRef, testRepo}
	retainedPartial := []string{testRepo, detailPath, baseRef, headRef, testRepo}
	exactBranches := DraftBranchObservation{
		Base: DraftBranchRef{State: "matches_intent", SHA: baseSHA},
		Head: DraftBranchRef{State: "matches_intent", SHA: headSHA},
	}
	moved := DraftBranchRef{State: "differs_from_intent", SHA: newSHA}
	missing := DraftBranchRef{State: "not_observed", Reason: "resource_unavailable"}
	tests := []struct {
		name, state, reason             string
		detail, list                    string
		unknown, link                   bool
		head, repo, last                string
		baseReply, headReply            testReply
		repoRecheck                     testReply
		firstDetailCode, lastDetailCode int
		requests                        int
		order                           []string
		branches                        *DraftBranchObservation
	}{
		{name: "known response", state: "draft_observed", reason: "exact_open_draft_observed", requests: 5},
		{name: "lost response", unknown: true, state: "draft_observed", reason: "exact_open_draft_observed", requests: 6},
		{name: "no match with exact refs", unknown: true, list: "[]", state: "unconfirmed", reason: "no_draft_observed",
			requests: 5, order: listPartial, branches: &exactBranches},
		{name: "retained PR missing with exact refs", firstDetailCode: http.StatusNotFound, state: "unconfirmed", reason: "draft_resource_unavailable",
			requests: 5, order: retainedPartial, branches: &exactBranches},
		{name: "retained PR disappears during readback", lastDetailCode: http.StatusNotFound, state: "unconfirmed", reason: "draft_resource_unavailable",
			requests: 6, order: []string{testRepo, detailPath, baseRef, headRef, detailPath, testRepo}, branches: &exactBranches},
		{name: "discovered PR missing with exact refs", unknown: true, firstDetailCode: http.StatusNotFound,
			state: "unconfirmed", reason: "draft_resource_unavailable", requests: 6,
			order: []string{testRepo, testRepo + "/pulls", detailPath, baseRef, headRef, testRepo}, branches: &exactBranches},
		{name: "discovered PR disappears during readback", unknown: true, lastDetailCode: http.StatusNotFound,
			state: "unconfirmed", reason: "draft_resource_unavailable", requests: 7,
			order: []string{testRepo, testRepo + "/pulls", detailPath, baseRef, headRef, detailPath, testRepo}, branches: &exactBranches},
		{name: "incomplete inventory", unknown: true, list: "null", state: "unconfirmed", reason: "draft_inventory_incomplete", requests: 2},
		{name: "more inventory", unknown: true, link: true, state: "unconfirmed", reason: "draft_inventory_incomplete", requests: 2},
		{name: "competing PR with exact refs", unknown: true, list: strings.TrimSuffix(list, "]") + `,{"number":4,"id":49}]`,
			state: "ambiguous", reason: "multiple_pull_requests_for_head", requests: 5, order: listPartial, branches: &exactBranches},
		{name: "base moved and head missing", unknown: true, list: "[]", state: "unconfirmed", reason: "no_draft_observed",
			baseReply: testReply{body: wireRef("main", newSHA)}, headReply: testReply{code: http.StatusNotFound},
			requests: 5, order: listPartial, branches: &DraftBranchObservation{Base: moved, Head: missing}},
		{name: "base missing and head moved", firstDetailCode: http.StatusNotFound, state: "unconfirmed", reason: "draft_resource_unavailable",
			baseReply: testReply{code: http.StatusNotFound}, headReply: testReply{body: wireRef("fixture/change", newSHA)},
			requests: 5, order: retainedPartial, branches: &DraftBranchObservation{Base: missing, Head: moved}},
		{name: "wrong exact ref and inaccessible peer", unknown: true, list: "[]", state: "unconfirmed", reason: "no_draft_observed",
			baseReply: testReply{body: wireRef("main/other", newSHA)}, headReply: testReply{code: http.StatusForbidden},
			requests: 5, order: listPartial, branches: &DraftBranchObservation{
				Base: DraftBranchRef{State: "unconfirmed", Reason: "identity_unconfirmed"},
				Head: DraftBranchRef{State: "unconfirmed", Reason: "access_or_rate_limit"},
			}},
		{name: "truncated and oversized commit IDs", unknown: true, list: "[]", state: "unconfirmed", reason: "no_draft_observed",
			baseReply: testReply{body: wireRef("main", "a")}, headReply: testReply{body: wireRef("fixture/change", newSHA+"b")},
			requests: 5, order: listPartial, branches: &DraftBranchObservation{
				Base: DraftBranchRef{State: "unconfirmed", Reason: "identity_unconfirmed"},
				Head: DraftBranchRef{State: "unconfirmed", Reason: "identity_unconfirmed"},
			}},
		{name: "changed repository ID suppresses branch observation", unknown: true, list: "[]", repoRecheck: testReply{body: foreignID},
			state: "blocked", reason: "repository_identity_changed", requests: 5, order: listPartial},
		{name: "changed repository name suppresses branch observation", unknown: true, list: "[]", repoRecheck: testReply{body: foreignName},
			state: "blocked", reason: "repository_identity_changed", requests: 5, order: listPartial},
		{name: "incomplete repository recheck suppresses branch observation", unknown: true, list: "[]", repoRecheck: testReply{body: `{}`},
			state: "unconfirmed", reason: "repository_identity_unconfirmed", requests: 5, order: listPartial},
		{name: "unavailable repository recheck suppresses branch observation", unknown: true, list: "[]", repoRecheck: testReply{code: http.StatusNotFound},
			state: "unconfirmed", reason: "repository_resource_unavailable", requests: 5, order: listPartial},
		{name: "same number different ID", unknown: true, list: `[{"number":3,"id":49}]`, state: "blocked", reason: "draft_identity_changed", requests: 3},
		{name: "unrelated repo", repo: foreignID, state: "blocked", reason: "repository_identity_changed", requests: 1},
		{name: "wrong head repository", detail: strings.ReplaceAll(exact, "9007199254740993", "9007199254740994"), state: "blocked", reason: "draft_repository_changed", requests: 2},
		{name: "wrong bot", detail: strings.ReplaceAll(exact, "9007199254740997", "9007199254740996"), state: "blocked", reason: "draft_correlation_unconfirmed", requests: 2},
		{name: "marker not pinned", detail: strings.ReplaceAll(exact, marker, baseSHA), state: "blocked", reason: "draft_correlation_unconfirmed", requests: 2},
		{name: "marker changed mid-read", last: strings.ReplaceAll(exact, marker, baseSHA), state: "blocked", reason: "draft_correlation_unconfirmed", requests: 5},
		{name: "branch moves", head: newSHA, state: "blocked", reason: "draft_head_changed", requests: 4},
		{name: "PR retargeted", detail: strings.ReplaceAll(exact, `"ref":"main"`, `"ref":"other"`), state: "blocked", reason: "draft_base_changed", requests: 2},
		{name: "already ready", detail: strings.ReplaceAll(exact, `"draft":true`, `"draft":false`), state: "blocked", reason: "pull_request_open_not_draft", requests: 5},
		{name: "previously closed", unknown: true, detail: strings.ReplaceAll(exact, `"state":"open"`, `"state":"closed"`), state: "blocked", reason: "pull_request_closed", requests: 6},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var retained DraftIDs
			if !tc.unknown {
				retained = DraftIDs{Number: 3, ID: draftID}
			}
			var calls, details, repositories atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				if len(tc.order) != 0 && (i >= len(tc.order) || r.URL.Path != tc.order[i]) {
					t.Errorf("unexpected request %d to %s, wanted sequence %v", i, r.URL.Path, tc.order)
				}
				if r.Method != http.MethodGet || r.ContentLength != 0 || len(r.Header.Values("Authorization")) != 0 ||
					len(r.Header.Values("Proxy-Authorization")) != 0 || len(r.Header.Values("Cookie")) != 0 ||
					r.Header.Get("X-GitHub-Api-Version") != apiVersion {
					t.Errorf("unexpected request method or headers: %s", r.Method)
				}
				switch r.URL.Path {
				case testRepo:
					p := chooseReply(tc.repo, repo)
					if repositories.Add(1) == 2 {
						p = chooseReply(tc.repoRecheck.body, p)
						if tc.repoRecheck.code != 0 {
							w.WriteHeader(tc.repoRecheck.code)
						}
					}
					fmt.Fprint(w, p)
				case testRepo + "/pulls":
					q := r.URL.Query()
					if !tc.unknown || len(q) != 3 || q.Get("head") != "fixture:fixture/change" || q.Get("state") != "all" || q.Get("per_page") != "50" {
						t.Errorf("unexpected pull inventory call: %s", r.URL.RawQuery)
					}
					if tc.link {
						w.Header().Set("Link", `<https://outside.invalid/next>; rel="next"`)
					}
					fmt.Fprint(w, chooseReply(tc.list, list))
				case detailPath:
					p := chooseReply(tc.detail, exact)
					code := tc.firstDetailCode
					if details.Add(1) == 2 {
						p = chooseReply(tc.last, p)
						code = tc.lastDetailCode
					}
					if code != 0 {
						w.WriteHeader(code)
					}
					fmt.Fprint(w, p)
				case baseRef:
					if tc.baseReply.code != 0 {
						w.WriteHeader(tc.baseReply.code)
					}
					fmt.Fprint(w, chooseReply(tc.baseReply.body, wireRef("main", baseSHA)))
				case headRef:
					if tc.headReply.code != 0 {
						w.WriteHeader(tc.headReply.code)
					}
					fmt.Fprint(w, chooseReply(tc.headReply.body, wireRef("fixture/change", chooseReply(tc.head, headSHA))))
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			client := anonymousClient()
			defer client.CloseIdleConnections()
			// The observation window is independent of the old intent's expiry.
			result, err := reconcileDraft(t.Context(), enrollment, intent, retained, client, s.URL, func() time.Time { return observedTime.Add(2 * time.Hour) })
			if err != nil || result.State != tc.state || result.Reason != tc.reason || result.APIRequests != tc.requests || int(calls.Load()) != tc.requests ||
				result.IntentBindingSHA256 != binding || result.Target != intent.Target {
				t.Fatalf("unexpected reconciliation: %+v (%v)", result, err)
			}
			observed := result.State == "draft_observed" || tc.reason == "pull_request_open_not_draft" || tc.reason == "pull_request_closed"
			if observed && (result.ObservedDraft == nil || *result.ObservedDraft != (DraftIDs{Number: 3, ID: draftID})) {
				t.Fatal("complete readback lost the exact returned PR identity")
			}
			if !observed && result.ObservedDraft != nil {
				t.Fatal("unconfirmed lookup emitted IDs as observations")
			}
			if (result.BranchObservation == nil) != (tc.branches == nil) || tc.branches != nil && *result.BranchObservation != *tc.branches {
				t.Fatalf("unexpected branch observation: got %+v, want %+v", result.BranchObservation, tc.branches)
			}
			raw, err := json.Marshal(result)
			if err != nil || strings.Contains(string(raw), marker) || strings.Contains(string(raw), "Synthetic draft") {
				t.Fatalf("receipt exposed remote body or marker: %s (%v)", raw, err)
			}
			if strings.Contains(string(raw), `"branch_observation":`) != (tc.branches != nil) ||
				strings.Contains(string(raw), `"sha":""`) || strings.Contains(string(raw), `"reason":""`) {
				t.Fatalf("branch observation did not omit unavailable fields: %s", raw)
			}
		})
	}
}

func TestReconcileRejectsInvalidIntentBeforeReading(t *testing.T) {
	e, target := inputs(t)
	target.DraftID, target.DraftNumber = 0, 0
	client := &http.Client{}
	input := DraftIntent{SchemaVersion: contracts.Version, Target: target, AppBotID: 87, Marker: contracts.SHA256([]byte("marker"))}
	for _, change := range []func(*DraftIntent){
		func(i *DraftIntent) { i.Target.DraftID, i.Target.DraftNumber = 48, 3 },
		func(i *DraftIntent) { i.Target.EnrollmentSHA256 = contracts.SHA256([]byte("foreign")) },
		func(i *DraftIntent) { i.Target.HeadSHA = headSHA[:8] },
		func(i *DraftIntent) { i.AppBotID = 0 },
		func(i *DraftIntent) { i.Marker = "" },
	} {
		i := input
		change(&i)
		got, err := reconcileDraft(t.Context(), e, i, DraftIDs{}, client, "", time.Now)
		if err == nil || got.APIRequests != 0 {
			t.Fatalf("invalid intent attempted readback: %+v (%v)", got, err)
		}
	}
	got, err := reconcileDraft(t.Context(), e, input, DraftIDs{Number: 3}, client, "", time.Now)
	if err == nil || got.APIRequests != 0 {
		t.Fatalf("incomplete retained IDs attempted readback: %+v (%v)", got, err)
	}
}

func chooseReply(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
