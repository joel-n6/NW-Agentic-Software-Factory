package github

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestTrialMergeReadback(t *testing.T) {
	publisher := TrialPublisher{Target: DelegatedTarget{
		Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1},
		Branch:     TrialBase, Issue: 9, PublisherBotID: 2,
		Pull: contracts.ReviewPullIdentity{PullNumber: 10, PullID: 11, Base: baseSHA, Head: headSHA},
	}}
	const identity = `{"id":11,"number":10,"draft":false,"user":{"id":2,"type":"Bot"},
 "base":{"repo":{"id":1},"ref":"` + TrialBase + `","sha":"` + baseSHA + `"},
 "head":{"repo":{"id":1},"ref":"joel/unattended-69-candidate-9","sha":"` + headSHA + `"},`
	const closed = identity + `"state":"closed","merged":true,"merged_at":"2026-01-02T00:00:00Z","merged_by":{"id":2,"type":"Bot"}}`
	const event = `{"event":"merged","commit_id":"` + newSHA + `","created_at":"2026-01-02T00:00:00Z","actor":{"id":2,"type":"Bot"}}`
	const timeline = "[" + event + "]"
	tree := strings.Repeat("d", len(headSHA))
	content := `"commit":{"tree":{"sha":"` + tree + `"}}`
	candidate := `{"sha":"` + headSHA + `",` + content + `}`
	parents := `{"sha":"` + newSHA + `",` + content + `,"parents":[{"sha":"` + baseSHA + `"},{"sha":"` + headSHA + `"}]}`
	const tip = `{"commit":{"sha":"` + newSHA + `"}}`
	const prPath = testRepo + "/pulls/10"
	const eventsPath = testRepo + "/issues/10/timeline?per_page=100"
	const commitPath = testRepo + "/commits/" + newSHA
	const headPath = testRepo + "/commits/" + headSHA
	const branchPath = testRepo + "/branches/joel%2Funattended-69-base"
	withSHA := func(sha string) string { return strings.TrimSuffix(closed, "}") + `,"merge_commit_sha":"` + sha + `"}` }
	for _, tc := range []struct{ name, path, body, want string }{
		{"omitted SHA", prPath, closed, ""},
		{"matching SHA", prPath, withSHA(newSHA), ""},
		{"conflicting SHA", prPath, withSHA(headSHA), "outcome differs"},
		{"wrong PR", prPath, strings.Replace(closed, `"id":11`, `"id":12`, 1), "identity differs"},
		{"wrong head", prPath, strings.Replace(closed, headSHA, baseSHA, 1), "identity differs"},
		{"wrong base", prPath, strings.Replace(closed, baseSHA, headSHA, 1), "identity differs"},
		{"other merger", prPath, strings.Replace(closed, `"merged_by":{"id":2`, `"merged_by":{"id":4`, 1), "outcome differs"},
		{"not merged", prPath, strings.Replace(closed, "true", "false", 1), "outcome differs"},
		{"malformed", prPath, "{", "PR unavailable"},
		{"missing event", eventsPath, "[]", "event missing"},
		{"duplicate", eventsPath, "[" + event + "," + event + "]", "event differs"},
		{"other actor", eventsPath, strings.Replace(timeline, `"id":2`, `"id":4`, 1), "event differs"},
		{"other time", eventsPath, strings.Replace(timeline, "00:00:00", "00:00:01", 1), "event differs"},
		{"other merge", eventsPath, strings.Replace(timeline, newSHA, headSHA, 1), "event differs"},
		{"paginated", eventsPath, timeline, "timeline incomplete"},
		{"full page", eventsPath, "[" + strings.Repeat("{},", 99) + event + "]", "timeline incomplete"},
		{"other commit", commitPath, strings.Replace(parents, newSHA, headSHA, 1), "ancestry unconfirmed"},
		{"wrong parents", commitPath, strings.NewReplacer(baseSHA, headSHA, headSHA, baseSHA).Replace(parents), "ancestry unconfirmed"},
		{"missing parent", commitPath, strings.Replace(parents, `,{"sha":"`+headSHA+`"}`, "", 1), "ancestry unconfirmed"},
		{"different merge tree", commitPath, strings.Replace(parents, tree, baseSHA, 1), "tree unconfirmed"},
		{"missing merge tree", commitPath, strings.Replace(parents, content, `"commit":{}`, 1), "tree unconfirmed"},
		{"invalid merge tree", commitPath, strings.Replace(parents, tree, "bad", 1), "tree unconfirmed"},
		{"different candidate tree", headPath, strings.Replace(candidate, tree, baseSHA, 1), "tree unconfirmed"},
		{"wrong candidate", headPath, strings.Replace(candidate, headSHA, newSHA, 1), "tree unconfirmed"},
		{"missing candidate tree", headPath, strings.Replace(candidate, content, `"commit":{}`, 1), "tree unconfirmed"},
		{"unavailable candidate", headPath, "{", "tree unconfirmed"},
		{"other tip", branchPath, strings.Replace(tip, newSHA, headSHA, 1), "tip differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := map[string]string{prPath: closed, eventsPath: timeline, commitPath: parents, headPath: candidate, branchPath: tip}
			replies[tc.path] = tc.body
			client := &http.Client{Transport: rateLimitTransport(func(r *http.Request) (*http.Response, error) {
				path := r.URL.RequestURI()
				body, ok := replies[path]
				if r.Method != http.MethodGet || !ok {
					t.Fatalf("unexpected request %s %s", r.Method, path)
				}
				delete(replies, path)
				headers := http.Header{}
				if tc.name == "paginated" && path == eventsPath {
					headers.Set("Link", "<next>; rel=next")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			got, err := publisher.confirmTrialMerge(t.Context(), &probe{client: client, origin: "https://example.invalid"}, newSHA)
			if tc.want == "" {
				if err != nil || got != newSHA || len(replies) != 0 {
					t.Fatalf("merge %q: %v, unread %v", got, err, replies)
				}
			} else if got != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected hold %q, got %q: %v", tc.want, got, err)
			}
		})
	}
}
