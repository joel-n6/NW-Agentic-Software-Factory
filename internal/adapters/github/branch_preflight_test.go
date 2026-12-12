package github

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	fixtureNamespaceInventory = testRepo + "/git/matching-refs/heads/factory-fixture"
	fixtureHeadInventory      = testRepo + "/git/matching-refs/heads/factory-fixture/change"
	fixtureExactHead          = testRepo + "/git/ref/heads/factory-fixture/change"
	fixtureExactBase          = testRepo + "/git/ref/heads/main"
	fixtureHashAlgorithm      = testRepo + "/hash-algorithm"
)

func branchPushTestReplies() map[string]testReply {
	replies := stagedTestReplies()
	replies[fixtureNamespaceInventory] = testReply{body: "[]"}
	replies[fixtureHeadInventory] = testReply{body: "[]"}
	replies[fixtureHashAlgorithm] = testReply{body: `{"hash_algorithm":"sha1"}`}
	return replies
}

func TestVerifyBranchPush(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 87, InstallationID: 88, AccountID: 142}
	baseWorkflow := testRepo + "/git/blobs/" + stagedWorkflowBlob
	cases := []struct {
		name, path, code string
		change           func(testReply) testReply
	}{
		{name: "exact branch publication preflight"},
		{name: "wrong account", path: testRepo, code: contracts.CodeConflict, change: stagedReplace(`"id":142`, `"id":141`)},
		{name: "wrong repository", path: testRepo, code: contracts.CodeConflict, change: stagedReplace("9007199254740993", "42")},
		{name: "wrong hash format", path: fixtureHashAlgorithm, code: contracts.CodeConflict, change: stagedReplace("sha1", "sha256")},
		{name: "hash format unavailable", path: fixtureHashAlgorithm, code: contracts.CodeUnknown, change: branchStatus(http.StatusNotFound)},
		{name: "unprotected main", path: testRepo + "/branches/main", code: contracts.CodeConflict, change: stagedReplace("true", "false")},
		{name: "existing head", path: fixtureNamespaceInventory, code: contracts.CodeConflict, change: branchInventory("factory-fixture/change")},
		{name: "ancestor collision", path: fixtureNamespaceInventory, code: contracts.CodeConflict, change: branchInventory("factory-fixture")},
		{name: "descendant collision", path: fixtureNamespaceInventory, code: contracts.CodeConflict, change: branchInventory("factory-fixture/change/nested")},
		{name: "prefix sibling", path: fixtureNamespaceInventory, change: branchInventory("factory-fixture/change-sibling")},
		{name: "outside requested prefix", path: fixtureNamespaceInventory, code: contracts.CodeUnknown, change: branchInventory("another/change")},
		{name: "incomplete ref inventory", path: fixtureNamespaceInventory, code: contracts.CodeUnknown, change: stagedPage},
		{name: "authorized namespace cannot be confirmed", path: fixtureNamespaceInventory, code: contracts.CodeUnknown, change: branchStatus(http.StatusForbidden)},
		{name: "previous draft", path: stagedTestInventoryPath(), code: contracts.CodeConflict, change: stagedReplace("[]", `[{"id":3,"number":1}]`)},
		{name: "mutable head", path: testRepo + "/rules/branches/factory-fixture%2Fchange?per_page=100", code: contracts.CodeConflict, change: stagedReplace("update", "required_signatures")},
		{name: "changed public base workflow", path: baseWorkflow, code: contracts.CodeConflict, change: func(testReply) testReply {
			return testReply{body: `{"sha":"` + stagedWorkflowBlob + `","encoding":"base64","content":"Cg=="}`}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replies := branchPushTestReplies()
			if tc.change != nil {
				reply, ok := replies[tc.path]
				if !ok {
					t.Fatal("missing fixture path", tc.path)
				}
				replies[tc.path] = tc.change(reply)
			}
			peer := branchReadFixture(t, replies, false)
			out, err := observeBranchPreflight(t.Context(), e, intent, app, "sha1", peer.Client(), peer.URL, func() time.Time { return observedTime })
			if tc.code == "" && (out.State != "branch_preflight_observed" || out.Target != intent.Target ||
				out.Installation != app || out.ObjectFormat != "sha1" || !out.ObservedAt.Equal(observedTime)) {
				t.Fatalf("preflight receipt did not record the reviewed target: %+v", out)
			}
			if tc.code != "" && out.State != "" {
				t.Fatalf("an incomplete preflight produced a successful receipt: %+v", out)
			}
			typed, ok := errors.AsType[*contracts.Error](err)
			if tc.code == "" && err != nil || tc.code != "" && (!ok || typed.Code != tc.code) {
				t.Fatalf("returned %v, want %q", err, tc.code)
			}
		})
	}
	t.Run("SHA-256 Git objects", func(t *testing.T) {
		replies := branchPushTestReplies()
		target := intent.Target
		long := func(sha string) string { return strings.Repeat(sha[:1], sha256.Size*2) }
		e.BaseRevision, target.BaseSHA, target.HeadSHA = long(baseSHA), long(baseSHA), long(headSHA)
		pin, err := contracts.Digest(e)
		if err != nil {
			t.Fatal(err)
		}
		target.EnrollmentSHA256 = pin
		replacements := []string{}
		for _, id := range []string{baseSHA, headSHA, stagedBaseTree, stagedHeadTree, stagedGitHubTree, stagedWorkflowTree, stagedWorkflowBlob} {
			replacements = append(replacements, id, long(id))
		}
		replacer := strings.NewReplacer(replacements...)
		longReplies := make(map[string]testReply, len(replies))
		for path, reply := range replies {
			reply.body = replacer.Replace(reply.body)
			longReplies[replacer.Replace(path)] = reply
		}
		longReplies[fixtureHashAlgorithm] = testReply{body: `{"hash_algorithm":"sha256"}`}
		peer := branchReadFixture(t, longReplies, false)
		if err := verifyBranchPush(t.Context(), e, target, app, "sha256", peer.Client(), peer.URL, func() time.Time { return observedTime }); err != nil {
			t.Fatal(err)
		}
	})
}

func TestBranchPreflightReportsGitHubRateLimitReset(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 87, InstallationID: 88, AccountID: 142}
	reset := observedTime.Add(22 * time.Minute)
	var reads atomic.Int32
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != testRepo || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected preflight request for %s", r.URL.Path)
		}
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(peer.Close)

	report, err := observeBranchPreflight(t.Context(), e, intent, app, "sha1",
		peer.Client(), peer.URL, func() time.Time { return observedTime })
	coded, ok := errors.AsType[*contracts.Error](err)
	if !ok || coded.Code != contracts.CodeUnknown ||
		!strings.Contains(coded.Message, "branch-reconcile at or after "+reset.Format(time.RFC3339)) {
		t.Fatalf("preflight returned %v, want a retry time of %s", err, reset)
	}
	if reads.Load() != 1 || report.State != "" {
		t.Fatalf("rate-limited preflight returned %s after %d requests", report.State, reads.Load())
	}
}

func TestBranchPreflightPreservesFractionalRetryAfter(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 87, InstallationID: 88, AccountID: 142}
	now := observedTime.Add(850 * time.Millisecond)
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(peer.Close)
	err := verifyBranchPush(t.Context(), e, intent.Target, app, "sha1",
		peer.Client(), peer.URL, func() time.Time { return now })
	coded, ok := errors.AsType[*contracts.Error](err)
	want := now.Add(2 * time.Second).Format(time.RFC3339Nano)
	if !ok || coded.Code != contracts.CodeUnknown || !strings.Contains(coded.Message, "branch-reconcile at or after "+want) {
		t.Fatalf("preflight returned %v, want precise retry time %s", err, want)
	}
}

func TestVerifyBranchPushRefsSkipsImmutableObjects(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AccountID: 142}
	replies := branchPushTestReplies()
	for path := range replies {
		if strings.Contains(path, "/git/commits/") || strings.Contains(path, "/git/trees/") || strings.Contains(path, "/git/blobs/") {
			delete(replies, path)
		}
	}
	peer := branchReadFixture(t, replies, false)
	if err := verifyBranchPushRefs(context.Background(), e, intent.Target, app, "sha1", peer.Client(), peer.URL, func() time.Time { return observedTime }, nil); err != nil {
		t.Fatal(err)
	}
}

func TestObserveBranchPush(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AccountID: 142}
	cases := []struct {
		name, state, base, head string
		replies                 map[string]testReply
		movedRepo               bool
	}{
		{name: "exact candidate", state: "branch_observed", base: "matches_intent", head: "matches_intent"},
		{name: "different head", state: "blocked", base: "matches_intent", head: "differs_from_intent", replies: map[string]testReply{
			fixtureExactHead: stagedReplace(headSHA, newSHA)(branchPushTestReplies()[fixtureExactHead])}},
		{name: "different base", state: "blocked", base: "differs_from_intent", head: "matches_intent", replies: map[string]testReply{
			fixtureExactBase: stagedReplace(baseSHA, newSHA)(branchPushTestReplies()[fixtureExactBase])}},
		{name: "proven absent head", state: "branch_not_observed", base: "matches_intent", head: "not_observed", replies: map[string]testReply{
			fixtureExactHead: {code: http.StatusNotFound}}},
		{name: "unconfirmed head after masked 404", state: "unconfirmed", base: "matches_intent", head: "unconfirmed", replies: map[string]testReply{
			fixtureExactHead: {code: http.StatusNotFound}, fixtureHeadInventory: {code: http.StatusNotFound}}},
		{name: "head access denied", state: "unconfirmed", base: "matches_intent", head: "unconfirmed", replies: map[string]testReply{
			fixtureExactHead: {code: http.StatusForbidden}}},
		{name: "head inventory disagrees", state: "unconfirmed", base: "matches_intent", head: "unconfirmed", replies: map[string]testReply{
			fixtureExactHead: {code: http.StatusNotFound}, fixtureHeadInventory: branchInventory("factory-fixture/change")(testReply{})}},
		{name: "incomplete absent head", state: "unconfirmed", base: "matches_intent", head: "unconfirmed", replies: map[string]testReply{
			fixtureExactHead: {code: http.StatusNotFound}, fixtureHeadInventory: stagedPage(testReply{body: "[]"})}},
		{name: "base unavailable", state: "unconfirmed", base: "unconfirmed", head: "matches_intent", replies: map[string]testReply{
			fixtureExactBase: {code: http.StatusForbidden}}},
		{name: "ownership changed on final read", state: "unconfirmed", movedRepo: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replies := branchPushTestReplies()
			for path, reply := range tc.replies {
				replies[path] = reply
			}
			peer := branchReadFixture(t, replies, tc.movedRepo)
			got, err := observeBranchPush(t.Context(), e, intent.Target, app, peer.Client(), peer.URL, func() time.Time { return observedTime.Add(24 * time.Hour) })
			if err != nil || got.State != tc.state {
				t.Fatalf("observe result %+v, %v", got, err)
			}
			if tc.movedRepo {
				if got.Branches != nil {
					t.Fatalf("moved repository exposed unconfirmed refs: %+v", got.Branches)
				}
				return
			}
			if got.Branches == nil || got.Branches.Base.State != tc.base || got.Branches.Head.State != tc.head {
				t.Fatalf("observed refs %+v, expected base=%s head=%s", got.Branches, tc.base, tc.head)
			}
		})
	}
}

func TestObserveBranchPushRetainsEarlierRateLimitDeadline(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AccountID: 142}
	replies := branchPushTestReplies()
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected branch observation request %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.RequestURI() {
		case fixtureExactBase:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case fixtureExactHead:
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			reply, ok := replies[r.URL.RequestURI()]
			if !ok {
				t.Errorf("unexpected branch observation path %s", r.URL.RequestURI())
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if reply.code != 0 {
				w.WriteHeader(reply.code)
			}
			_, _ = w.Write([]byte(reply.body))
		}
	}))
	t.Cleanup(peer.Close)
	got, err := observeBranchPush(t.Context(), e, intent.Target, app, peer.Client(), peer.URL,
		func() time.Time { return observedTime })
	if err != nil || got.State != "unconfirmed" || !got.RetryAt.Equal(observedTime.Add(2*time.Minute)) {
		t.Fatalf("later bare rate limit erased earlier retry deadline: %+v, %v", got, err)
	}
}

func TestObserveBranchPushDoesNotExtendElapsedRetryAfter(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AccountID: 142}
	replies := branchPushTestReplies()
	var elapsed atomic.Int64
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case fixtureExactBase:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		case fixtureExactHead:
			elapsed.Store(3)
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			reply, ok := replies[r.URL.RequestURI()]
			if !ok {
				t.Errorf("unexpected branch observation path %s", r.URL.RequestURI())
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(reply.body))
		}
	}))
	t.Cleanup(peer.Close)
	now := func() time.Time { return observedTime.Add(time.Duration(elapsed.Load()) * time.Second) }
	got, err := observeBranchPush(t.Context(), e, intent.Target, app, peer.Client(), peer.URL, now)
	if err != nil || got.State != "unconfirmed" || !got.RetryAt.IsZero() {
		t.Fatalf("elapsed Retry-After was extended by later reads: %+v, %v", got, err)
	}
}

func branchReadFixture(t *testing.T, replies map[string]testReply, movedRepo bool) *httptest.Server {
	t.Helper()
	repoReads := 0
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-GitHub-Api-Version") != apiVersion {
			t.Errorf("unexpected public read request method or headers for %s", r.URL.RequestURI())
		}
		path := r.URL.RequestURI()
		reply, ok := replies[path]
		if !ok {
			t.Errorf("unexpected public read %s", path)
			http.NotFound(w, r)
			return
		}
		if path == testRepo && movedRepo {
			repoReads++
			if repoReads > 1 {
				reply = stagedReplace(`"id":142`, `"id":141`)(reply)
			}
		}
		if reply.link != "" {
			w.Header().Set("Link", reply.link)
		}
		if reply.code != 0 {
			w.WriteHeader(reply.code)
		}
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(peer.Close)
	return peer
}

func branchInventory(branch string) func(testReply) testReply {
	return func(reply testReply) testReply {
		reply.body = `[{"ref":"refs/heads/` + branch + `","object":{"type":"commit","sha":"` + headSHA + `"}}]`
		return reply
	}
}

func branchStatus(status int) func(testReply) testReply {
	return func(testReply) testReply { return testReply{code: status} }
}
