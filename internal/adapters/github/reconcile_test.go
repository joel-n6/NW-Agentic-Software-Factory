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
	enrollment, target := inputs(t)
	const draftID = 9007199254740995
	const botID = 9007199254740997
	target.DraftID, target.DraftNumber = 0, 0
	marker := contracts.SHA256([]byte("fixture opaque publication marker"))
	intent := DraftIntent{SchemaVersion: contracts.Version, Target: target, AppBotID: botID, Marker: marker}
	binding, _ := contracts.Digest(intent)
	body := "Synthetic draft\n\n<!-- factory-draft-intent: " + marker + " -->\n"
	exact := strings.Replace(wirePR(), `"id":48`, fmt.Sprintf(`"id":%d`, draftID), 1)
	exact = strings.TrimSuffix(exact, "}") + fmt.Sprintf(`,"user":{"id":%d,"type":"Bot"},"body":%q}`, botID, body)
	list := fmt.Sprintf(`[{"number":3,"id":%d}]`, draftID)
	tests := []struct {
		name, state, reason string
		detail, list        string
		unknown, link       bool
		head, repo, last    string
		requests            int
	}{
		{name: "known response", state: "draft_observed", reason: "exact_open_draft_observed", requests: 5},
		{name: "lost response", unknown: true, state: "draft_observed", reason: "exact_open_draft_observed", requests: 6},
		{name: "no match", unknown: true, list: "[]", state: "unconfirmed", reason: "no_draft_observed", requests: 2},
		{name: "incomplete inventory", unknown: true, list: "null", state: "unconfirmed", reason: "draft_inventory_incomplete", requests: 2},
		{name: "more inventory", unknown: true, link: true, state: "unconfirmed", reason: "draft_inventory_incomplete", requests: 2},
		{name: "competing PR", unknown: true, list: strings.TrimSuffix(list, "]") + `,{"number":4,"id":49}]`, state: "ambiguous", reason: "multiple_pull_requests_for_head", requests: 2},
		{name: "same number different ID", unknown: true, list: `[{"number":3,"id":49}]`, state: "blocked", reason: "draft_identity_changed", requests: 3},
		{name: "unrelated repo", repo: `{"id":9007199254740994,"full_name":"fixture/example"}`, state: "blocked", reason: "repository_identity_changed", requests: 1},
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
			var details atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
					r.Header.Get("X-GitHub-Api-Version") != apiVersion {
					t.Errorf("unexpected request method or headers: %s", r.Method)
				}
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, chooseReply(tc.repo, `{"id":9007199254740993,"full_name":"fixture/example"}`))
				case testRepo + "/pulls":
					q := r.URL.Query()
					if !tc.unknown || len(q) != 3 || q.Get("head") != "fixture:fixture/change" || q.Get("state") != "all" || q.Get("per_page") != "50" {
						t.Errorf("unexpected pull inventory call: %s", r.URL.RawQuery)
					}
					if tc.link {
						w.Header().Set("Link", `<https://outside.invalid/next>; rel="next"`)
					}
					fmt.Fprint(w, chooseReply(tc.list, list))
				case testRepo + "/pulls/3":
					p := chooseReply(tc.detail, exact)
					if details.Add(1) == 2 {
						p = chooseReply(tc.last, p)
					}
					fmt.Fprint(w, p)
				case testRepo + "/git/ref/heads/main":
					fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"sha":%q,"type":"commit"}}`, baseSHA)
				case testRepo + "/git/ref/heads/fixture/change":
					fmt.Fprintf(w, `{"ref":"refs/heads/fixture/change","object":{"sha":%q,"type":"commit"}}`, chooseReply(tc.head, headSHA))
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
			if err != nil || result.State != tc.state || result.Reason != tc.reason || result.APIRequests != tc.requests ||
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
			raw, err := json.Marshal(result)
			if err != nil || strings.Contains(string(raw), marker) || strings.Contains(string(raw), "Synthetic draft") {
				t.Fatalf("receipt exposed remote body or marker: %s (%v)", raw, err)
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
