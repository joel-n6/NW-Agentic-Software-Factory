package github

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	stagedBaseTree     = "4444444444444444444444444444444444444444"
	stagedHeadTree     = "5555555555555555555555555555555555555555"
	stagedGitHubTree   = "6666666666666666666666666666666666666666"
	stagedWorkflowTree = "7777777777777777777777777777777777777777"
	stagedWorkflowBlob = "8888888888888888888888888888888888888888"
)

func stagedTestIntent(t *testing.T) (contracts.Enrollment, DraftIntent) {
	t.Helper()
	e, target := inputs(t)
	target.DraftNumber, target.DraftID = 0, 0
	target.HeadBranch = "factory-fixture/change"
	target.CheckName, target.CheckAppID = fixtureDraftCheck, fixtureCheckAppID
	return e, DraftIntent{SchemaVersion: contracts.Version, Target: target, AppBotID: 42, Marker: strings.Repeat("9", 64)}
}

func stagedTestInventoryPath() string {
	query := url.Values{"head": {"fixture:factory-fixture/change"}, "state": {"all"}, "per_page": {strconv.Itoa(pageSize)}}
	return testRepo + "/pulls?" + query.Encode()
}

const stagedTestHeadRules = `[
	{"type":"update","ruleset_source_type":"Repository","ruleset_source":"fixture/example","ruleset_id":1234},
	{"type":"deletion","ruleset_source_type":"Repository","ruleset_source":"fixture/example","ruleset_id":1234}
]`

func stagedTestHeadRulesPath(head string) string {
	return testRepo + "/rules/branches/" + url.PathEscape(head) + "?per_page=100"
}

func stagedTestReplies() map[string]testReply {
	template, err := os.ReadFile("../../../examples/github-draft-fixture/factory-fixture.yml")
	if err != nil {
		panic(err)
	}
	return map[string]testReply{
		testRepo:                    {body: `{"id":9007199254740993,"full_name":"fixture/example","private":false,"archived":false,"disabled":false,"visibility":"public","default_branch":"main","owner":{"id":142,"login":"fixture","type":"User"}}`},
		testRepo + "/branches/main": {body: `{"name":"main","protected":true,"commit":{"sha":"` + baseSHA + `"}}`},
		testRepo + "/git/ref/heads/factory-fixture/change": {body: `{"ref":"refs/heads/factory-fixture/change","object":{"type":"commit","sha":"` + headSHA + `"}}`},
		testRepo + "/git/ref/heads/main":                   {body: `{"ref":"refs/heads/main","object":{"type":"commit","sha":"` + baseSHA + `"}}`},
		stagedTestHeadRulesPath("factory-fixture/change"):  {body: stagedTestHeadRules},
		stagedTestInventoryPath():                          {body: "[]"},
		testRepo + "/rules/branches/main?per_page=100": {body: fmt.Sprintf(`[
			{"type":"pull_request","parameters":{"required_approving_review_count":1}},
			{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[{"context":%q,"integration_id":%d}]}}
		]`, fixtureDraftCheck, fixtureCheckAppID)},
		testRepo + "/git/commits/" + baseSHA:          {body: fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q},"parents":[]}`, baseSHA, stagedBaseTree)},
		testRepo + "/git/commits/" + headSHA:          {body: fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q},"parents":[{"sha":%q}]}`, headSHA, stagedHeadTree, baseSHA)},
		testRepo + "/git/trees/" + stagedBaseTree:     {body: stagedTestTree(stagedBaseTree, ".github", "040000", "tree", stagedGitHubTree)},
		testRepo + "/git/trees/" + stagedHeadTree:     {body: stagedTestTree(stagedHeadTree, ".github", "040000", "tree", stagedGitHubTree)},
		testRepo + "/git/trees/" + stagedGitHubTree:   {body: stagedTestTree(stagedGitHubTree, "workflows", "040000", "tree", stagedWorkflowTree)},
		testRepo + "/git/trees/" + stagedWorkflowTree: {body: stagedTestTree(stagedWorkflowTree, fixtureWorkflowName, "100644", "blob", stagedWorkflowBlob)},
		testRepo + "/git/blobs/" + stagedWorkflowBlob: {body: fmt.Sprintf(`{"sha":%q,"encoding":"base64","content":%q}`, stagedWorkflowBlob, base64.StdEncoding.EncodeToString(template))},
	}
}

func stagedTestTree(sha, path, mode, kind, child string) string {
	return fmt.Sprintf(`{"sha":%q,"truncated":false,"tree":[{"path":%q,"mode":%q,"type":%q,"sha":%q}]}`, sha, path, mode, kind, child)
}

func TestStagedWorkflowPin(t *testing.T) {
	template, err := os.ReadFile("../../../examples/github-draft-fixture/factory-fixture.yml")
	if err != nil {
		t.Fatal(err)
	}
	if digest := contracts.SHA256(template); digest != fixtureWorkflowSHA256 {
		t.Fatalf("reviewed fixture digest changed to %s", digest)
	}
}

func TestVerifyStagedDraft(t *testing.T) {
	rules := testRepo + "/rules/branches/main?per_page=100"
	headRules := "/repos/fixture/example/rules/branches/factory-fixture%2Fchange?per_page=100"
	tree := testRepo + "/git/trees/" + stagedWorkflowTree
	originalTree := strings.Repeat("c", len(headSHA))
	tests := []struct {
		name   string
		path   string
		change func(testReply) testReply
		want   string
		repair bool
	}{
		{name: "exact staged target"},
		{name: "one repaired successor with the same reviewed workflow", repair: true},
		{name: "repair parent descended from a different base", repair: true, path: testRepo + "/git/commits/" + newSHA,
			change: stagedReplace(baseSHA, headSHA), want: contracts.CodeConflict},
		{name: "reviewed parent was skipped", repair: true, path: testRepo + "/git/commits/" + headSHA,
			change: stagedReplace(newSHA, baseSHA), want: contracts.CodeConflict},
		{name: "original repair parent does not contain the reviewed workflow", repair: true, path: testRepo + "/git/trees/" + originalTree,
			change: stagedReplace(".github", ".GitHub"), want: contracts.CodeConflict},
		{name: "wrong repository", path: testRepo, change: stagedReplace("9007199254740993", "42"), want: contracts.CodeConflict},
		{name: "missing public metadata", path: testRepo, change: stagedReplace(`"private":false,`, ""), want: contracts.CodeConflict},
		{name: "unprotected base", path: testRepo + "/branches/main", change: stagedReplace("true", "false"), want: contracts.CodeConflict},
		{name: "changed base", path: testRepo + "/branches/main", change: stagedReplace(baseSHA, newSHA), want: contracts.CodeConflict},
		{name: "changed head", path: testRepo + "/git/ref/heads/factory-fixture/change", change: stagedReplace(headSHA, newSHA), want: contracts.CodeConflict},
		{name: "used head", path: stagedTestInventoryPath(), change: stagedReplace("[]", `[{"id":3,"number":1}]`), want: contracts.CodeConflict},
		{name: "incomplete head inventory", path: stagedTestInventoryPath(), change: stagedPage, want: contracts.CodeUnknown},
		{name: "no required human approval", path: rules, change: stagedReplace("count\":1", "count\":0"), want: contracts.CodeConflict},
		{name: "unpinned producer", path: rules, change: stagedReplace("15368", "42"), want: contracts.CodeConflict},
		{name: "outdated checks accepted", path: rules, change: stagedReplace("true", "false"), want: contracts.CodeConflict},
		{name: "partial rules", path: rules, change: stagedPage, want: contracts.CodeUnknown},
		{name: "missing head deletion rule", path: headRules, change: stagedReplace(`"deletion"`, `"creation"`), want: contracts.CodeConflict},
		{name: "missing head update rule", path: headRules, change: stagedReplace(`"update"`, `"creation"`), want: contracts.CodeConflict},
		{name: "explicitly disallowed fetch and merge", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":{"update_allows_fetch_and_merge":false}`)},
		{name: "fetch and merge allowed", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":{"update_allows_fetch_and_merge":true}`), want: contracts.CodeConflict},
		{name: "null update parameters", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":null`), want: contracts.CodeUnknown},
		{name: "null update flag", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":{"update_allows_fetch_and_merge":null}`), want: contracts.CodeUnknown},
		{name: "nonboolean update flag", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":{"update_allows_fetch_and_merge":"false"}`), want: contracts.CodeUnknown},
		{name: "unknown update option", path: headRules, change: stagedReplace(`"type":"update"`, `"type":"update","parameters":{"alternate":false}`), want: contracts.CodeUnknown},
		{name: "null deletion parameters", path: headRules, change: stagedReplace(`"type":"deletion"`, `"type":"deletion","parameters":null`), want: contracts.CodeUnknown},
		{name: "incomplete head rule", path: headRules, change: stagedReplace(`"type":"update",`, ""), want: contracts.CodeUnknown},
		{name: "partial head rules", path: headRules, change: stagedPage, want: contracts.CodeUnknown},
		{name: "unavailable head rules", path: headRules, change: func(testReply) testReply { return testReply{code: http.StatusForbidden} }, want: contracts.CodeUnknown},
		{name: "different candidate parent", path: testRepo + "/git/commits/" + headSHA, change: stagedReplace(baseSHA, newSHA), want: contracts.CodeConflict},
		{name: "case aliased GitHub root", path: testRepo + "/git/trees/" + stagedHeadTree, change: stagedReplace(".github", ".GitHub"), want: contracts.CodeConflict},
		{name: "truncated workflow tree", path: tree, change: stagedReplace("false", "true"), want: contracts.CodeUnknown},
		{name: "symlink workflow", path: tree, change: stagedReplace("100644", "120000"), want: contracts.CodeConflict},
		{name: "extra workflow", path: tree, change: stagedReplace("}]}", `},{"mode":"100644","type":"blob","path":"other.yml","sha":"`+stagedWorkflowBlob+`"}]}`), want: contracts.CodeConflict},
		{name: "changed workflow bytes", path: testRepo + "/git/blobs/" + stagedWorkflowBlob, change: func(testReply) testReply {
			return testReply{body: `{"sha":"` + stagedWorkflowBlob + `","encoding":"base64","content":"Cg=="}`}
		}, want: contracts.CodeConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, intent := stagedTestIntent(t)
			replies := stagedTestReplies()
			if tc.repair {
				intent.RepairParentSHA = newSHA
				replies[testRepo+"/git/commits/"+headSHA] = stagedReplace(baseSHA, newSHA)(replies[testRepo+"/git/commits/"+headSHA])
				replies[testRepo+"/git/commits/"+newSHA] = testReply{body: fmt.Sprintf(
					`{"sha":%q,"tree":{"sha":%q},"parents":[{"sha":%q}]}`, newSHA, originalTree, baseSHA)}
				replies[testRepo+"/git/trees/"+originalTree] = testReply{body: stagedTestTree(originalTree, ".github", "040000", "tree", stagedGitHubTree)}
			}
			if tc.change != nil {
				replies[tc.path] = tc.change(replies[tc.path])
			}
			verify := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected request %s %s with credential present %t", r.Method, r.URL.Path, r.Header.Get("Authorization") != "")
				}
				reply, ok := replies[r.URL.RequestURI()]
				if !ok {
					t.Errorf("unexpected request %s", r.URL.RequestURI())
					http.NotFound(w, r)
					return
				}
				if reply.link != "" {
					w.Header().Set("Link", reply.link)
				}
				if reply.code != 0 {
					w.WriteHeader(reply.code)
				}
				_, _ = w.Write([]byte(reply.body))
			}))
			defer verify.Close()
			err := verifyStagedDraft(context.Background(), e, intent, verify.Client(), verify.URL, func() time.Time { return observedTime })
			typed, ok := errors.AsType[*contracts.Error](err)
			if tc.want == "" && err != nil || tc.want != "" && (!ok || typed.Code != tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestVerifyStagedDraftRefsRechecksNestedHeadRestrictions(t *testing.T) {
	e, intent := stagedTestIntent(t)
	const head = "factory-fixture/nested/change"
	const rulesPath = testRepo + "/rules/branches/factory-fixture%2Fnested%2Fchange?per_page=100"
	intent.Target.HeadBranch = head
	replies := stagedTestReplies()
	delete(replies, stagedTestHeadRulesPath("factory-fixture/change"))
	delete(replies, stagedTestInventoryPath())
	replies[testRepo+"/git/ref/heads/"+head] = testReply{body: wireRef(head, headSHA)}
	inventory := strings.Replace(stagedTestInventoryPath(), "fixture%2Fchange", "fixture%2Fnested%2Fchange", 1)
	replies[inventory] = testReply{body: "[]"}

	for _, test := range []struct {
		name  string
		rules string
		want  string
	}{
		{"active custody", stagedTestHeadRules, ""},
		{"custody changed after preflight", `[{"type":"deletion"}]`, contracts.CodeConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			var checked atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.RequestURI()
				if path == rulesPath {
					checked.Store(true)
					_, _ = w.Write([]byte(test.rules))
					return
				}
				reply, ok := replies[path]
				if !ok || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected request: %s %s", r.Method, path)
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(reply.body))
			}))
			defer server.Close()
			err := verifyStagedDraftRefs(t.Context(), e, intent, server.Client(), server.URL, func() time.Time { return observedTime })
			typed, ok := errors.AsType[*contracts.Error](err)
			if !checked.Load() || (test.want == "" && err != nil) || (test.want != "" && (!ok || typed.Code != test.want)) {
				t.Fatalf("checked nested head %v, got %v, want %q", checked.Load(), err, test.want)
			}
		})
	}
}

func TestVerifyStagedDraftRejectsInvalidIntentBeforeRequests(t *testing.T) {
	cases := []struct {
		name   string
		change func(*DraftIntent)
		want   string
	}{
		{"expired", func(intent *DraftIntent) { intent.Target.Deadline = observedTime }, contracts.CodeExpired},
		{"deadline exceeds epoch", func(intent *DraftIntent) { intent.Target.Deadline = observedTime.Add(2 * time.Hour) }, contracts.CodeExpired},
		{"other branch", func(intent *DraftIntent) { intent.Target.HeadBranch = "topic/another" }, contracts.CodeInvalid},
		{"cross repository", func(intent *DraftIntent) { intent.Target.HeadRepositoryID++ }, contracts.CodeInvalid},
		{"mismatched object format", func(intent *DraftIntent) { intent.Target.HeadSHA += "22" }, contracts.CodeInvalid},
		{"empty marker", func(intent *DraftIntent) { intent.Marker = "" }, contracts.CodeInvalid},
		{"already issued IDs", func(intent *DraftIntent) { intent.Target.DraftID = 42 }, contracts.CodeInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, intent := stagedTestIntent(t)
			tc.change(&intent)
			// A nil client proves that invalid local conditions cannot reach GitHub.
			err := verifyStagedDraft(context.Background(), e, intent, nil, "", func() time.Time { return observedTime })
			if got, ok := errors.AsType[*contracts.Error](err); !ok || got.Code != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func stagedReplace(old, new string) func(testReply) testReply {
	return func(reply testReply) testReply {
		reply.body = strings.Replace(reply.body, old, new, 1)
		return reply
	}
}

func stagedPage(reply testReply) testReply {
	reply.link = `<https://example.invalid/next>; rel="next"`
	return reply
}

func TestInspectStagedBranch(t *testing.T) {
	e, intent := stagedTestIntent(t)
	app := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 87, InstallationID: 88, AccountID: 142}
	intent.Target.Deadline = observedTime.Add(-time.Minute)
	for _, moved := range []bool{false, true} {
		replies := stagedTestReplies()
		var reads atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected write or credential")
			}
			reply, ok := replies[r.URL.RequestURI()]
			if !ok {
				t.Errorf("unexpected request %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			if r.URL.RequestURI() == fixtureExactHead && reads.Add(1) == 2 && moved {
				reply.body = strings.ReplaceAll(reply.body, headSHA, newSHA)
			}
			fmt.Fprint(w, reply.body)
		}))
		out, err := inspectStagedBranch(t.Context(), e, intent, app, srv.Client(), srv.URL, func() time.Time { return observedTime })
		srv.Close()
		want := "branch_observed"
		if moved {
			want = "blocked"
		}
		if err != nil || out.State != want || out.Target != intent.Target || reads.Load() != 2 {
			t.Fatalf("moved=%t state=%s reads=%d err=%v", moved, out.State, reads.Load(), err)
		}
	}
}
