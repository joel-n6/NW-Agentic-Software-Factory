package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
		{"before reservation", prPath, strings.Replace(closed, "2026-01-02T00:00:00Z", "2026-01-01T23:59:59Z", 1), "outside the reserved window"},
		{"after cleanup", prPath, strings.Replace(closed, "2026-01-02T00:00:00Z", "2026-01-02T00:00:02Z", 1), "outside the reserved window"},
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
		{"bad event revision", eventsPath, strings.Replace(timeline, newSHA, "../other", 1), "event differs"},
		{"short event revision", eventsPath, strings.Replace(timeline, newSHA, newSHA[:7], 1), "event differs"},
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
		for _, mode := range []string{"acknowledged", "lost", "bounded acknowledged", "bounded lost"} {
			if tc.want == "outside the reserved window" && !strings.HasPrefix(mode, "bounded") {
				continue
			}
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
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
				merged := true
				reply := trialMergeReply{Merged: &merged, SHA: newSHA}
				var writeErr error
				if strings.HasSuffix(mode, "lost") {
					reply = trialMergeReply{}
					writeErr = trialWriteOutcome(AppScopeObservation{State: "verified", RevocationStatus: "revoked"}, errMergeReplyLost)
				}
				p := &probe{client: client, origin: "https://example.invalid"}
				var result TrialMergeResult
				var err error
				if strings.HasPrefix(mode, "bounded") {
					ack, ackErr := mergeAcknowledgment(reply, writeErr)
					if ackErr != nil {
						t.Fatal(ackErr)
					}
					at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
					result, err = publisher.confirmMergeOutcome(t.Context(), p, ack, at.Add(time.Millisecond), at.Add(time.Second))
				} else {
					result, err = publisher.finishTrialMerge(t.Context(), p, reply, writeErr)
				}
				if tc.want == "" {
					if err != nil || result.Revision != newSHA || result.Reconciled != strings.HasSuffix(mode, "lost") || len(replies) != 0 {
						t.Fatalf("merge %+v: %v, unread %v", result, err, replies)
					}
				} else if result != (TrialMergeResult{}) || err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected hold %q, got %+v: %v", tc.want, result, err)
				}
			})
		}
	}
}

func TestTrialMergeHoldsBeforeReadback(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name  string
		reply trialMergeReply
		err   error
	}{
		{"refused", trialMergeReply{Merged: &no, SHA: newSHA}, nil},
		{"empty", trialMergeReply{}, nil},
		{"missing revision", trialMergeReply{Merged: &yes}, nil},
		{"conflicting response", trialMergeReply{Merged: &yes, SHA: newSHA}, errMergeReplyLost},
		{"HTTP failure", trialMergeReply{}, hostedHold("publication uncertain")},
		{"unconfirmed revocation", trialMergeReply{}, trialWriteOutcome(AppScopeObservation{State: "verified", RevocationStatus: "unconfirmed"}, errMergeReplyLost)},
		{"unconfirmed scope", trialMergeReply{}, trialWriteOutcome(AppScopeObservation{State: "unconfirmed", RevocationStatus: "revoked"}, errMergeReplyLost)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No probe is available. A held operation must not request any read.
			result, err := (TrialPublisher{}).finishTrialMerge(t.Context(), nil, tc.reply, tc.err)
			if err == nil || result != (TrialMergeResult{}) {
				t.Fatalf("unexpected result %+v, %v", result, err)
			}
		})
	}
}

func TestTrialMergeTransport(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"drop", 0}, {"denied", 405}, {"conflict", 409}, {"quota", 429}, {"invalid", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const path = "/pulls/10/merge"
			raw := []byte(`{"merge_method":"merge","sha":"` + headSHA + `"}`)
			var requests atomic.Int32
			var reserved atomic.Bool
			pub := TrialPublisher{Target: DelegatedTarget{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1}, Pull: contracts.ReviewPullIdentity{PullNumber: 10, Base: baseSHA, Head: headSHA}},
				Guard: func(context.Context) error { return nil },
				Reserve: func(i TrialWriteIntent) error {
					if i.Operation != "merge" || i.Head != headSHA || i.RequestSHA256 != contracts.SHA256(raw) {
						t.Fatal("unexpected reservation")
					}
					if !reserved.CompareAndSwap(false, true) {
						return os.ErrExist
					}
					return nil
				}}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil || !reserved.Load() || r.Method != http.MethodPut || r.URL.Path != pub.root()+path || string(data) != string(raw) {
					t.Error("unexpected merge request")
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			}))
			defer srv.Close()
			api := appScopeHTTP{origin: srv.URL, client: srv.Client(), version: apiVersion, now: time.Now}
			send := func() error {
				return pub.writeOnce(t.Context(), time.Now().Add(time.Minute), path, "", raw, func() error {
					_, code, why := api.request(t.Context(), http.MethodPut, pub.root()+path, "", string(raw), 200, &trialMergeReply{})
					return pub.trialResponse(http.MethodPut, path, code, why)
				})
			}
			if err := send(); err == nil || errors.Is(err, errMergeReplyLost) != (tc.status == 0) {
				t.Fatalf("unexpected outcome %v", err)
			}
			if err := send(); !errors.Is(err, os.ErrExist) || requests.Load() != 1 {
				t.Fatalf("replay %v, requests %d", err, requests.Load())
			}
		})
	}
}
