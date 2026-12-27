package github

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestTrialPullInventoryScope(t *testing.T) {
	b := readerFixture()
	root := "/repos/fixture/example"
	exact := root + "/pulls?head=fixture%3Ajoel%2Funattended-69-candidate-70&per_page=50&state=all"
	if !b.allows(exact) {
		t.Fatal("trial lookup denied")
	}
	for _, path := range []string{
		root + "/pulls", root + pullsForHead("other", trialBranch(70)), root + pullsForHead("fixture", trialBranch(71)),
		root + pullsForHead("fixture", "main"), strings.Replace(exact, "state=all", "state=open", 1), exact + "&page=2",
	} {
		if b.allows(path) {
			t.Fatal(path)
		}
	}
}

func TestTrialOpenReadback(t *testing.T) {
	b := readerFixture()
	pub := TrialPublisher{Target: DelegatedTarget{
		Repository: b.Repository, Branch: TrialBase, Issue: b.Issue, PublisherBotID: 2,
		Pull: contracts.ReviewPullIdentity{Scope: contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "source"}, Base: baseSHA, Head: headSHA},
	}}
	request := map[string]string{"title": "Verify", "body": "Review this"}
	const reply = `{"id":11,"number":10,"state":"open","draft":false,"merged":false,"user":{"id":2,"type":"Bot"},
 "title":"Verify","body":"Review this",
 "base":{"repo":{"id":12},"ref":"` + TrialBase + `","sha":"` + baseSHA + `"},
 "head":{"repo":{"id":12},"ref":"joel/unattended-69-candidate-70","sha":"` + headSHA + `"}}`
	const row = `{"id":11,"number":10}`
	const inventory = "[" + row + "]"
	index := pub.root() + pullsForHead("fixture", pub.branch())
	detail := pub.root() + "/pulls/10"
	lost := pub.trialResponse(http.MethodPost, "/pulls", 0, "request_unavailable")
	clean := AppScopeObservation{State: "verified", RevocationStatus: "revoked"}
	var acknowledged trialOpenReply
	if err := json.Unmarshal([]byte(reply), &acknowledged); err != nil {
		t.Fatal(err)
	}
	want := pub.Target.Pull
	want.PullID, want.PullNumber = 11, 10
	if got, err := pub.finishTrialOpen(t.Context(), nil, request, acknowledged, nil); err != nil || got.Pull != want || got.Reconciled {
		t.Fatal(got, err)
	}
	for _, tc := range []struct {
		name  string
		reply trialOpenReply
		err   error
	}{
		{"partial", acknowledged, lost},
		{"unconfirmed cleanup", trialOpenReply{}, trialWriteOutcome(AppScopeObservation{State: "verified"}, lost)},
		{"unverified scope", trialOpenReply{}, trialWriteOutcome(AppScopeObservation{RevocationStatus: "revoked"}, lost)},
		{"quota", trialOpenReply{}, pub.trialResponse("POST", "/pulls", 429, "request_unavailable")},
		{"malformed", trialOpenReply{}, pub.trialResponse("POST", "/pulls", 201, "invalid_response")},
		{"branch", trialOpenReply{}, pub.trialResponse("POST", "/git/refs", 0, "request_unavailable")},
		{"merge", trialOpenReply{}, errMergeReplyLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := pub.finishTrialOpen(t.Context(), nil, request, tc.reply, tc.err); err == nil || got != (TrialOpenResult{}) {
				t.Fatal(got, err)
			}
		})
	}
	replace := func(from, to string) string { return strings.Replace(reply, from, to, 1) }
	for _, tc := range []struct{ name, list, pr string }{
		{"exact", inventory, reply},
		{"absent", "[]", ""}, {"duplicate", "[" + row + "," + row + "]", ""}, {"paginated", inventory, ""}, {"missing ID", `[{"number":10}]`, ""},
		{"replaced", inventory, replace(`"id":11`, `"id":13`)}, {"renumbered", inventory, replace(`"number":10`, `"number":20`)},
		{"closed", inventory, replace("open", "closed")}, {"draft", inventory, replace("false", "true")},
		{"retargeted", inventory, replace(TrialBase, "main")}, {"new base", inventory, replace(baseSHA, newSHA)},
		{"new head", inventory, replace(headSHA, newSHA)}, {"other branch", inventory, replace("candidate-70", "candidate-71")},
		{"fork", inventory, strings.ReplaceAll(reply, `"id":12`, `"id":15`)},
		{"different bot", inventory, replace(`"id":2`, `"id":4`)}, {"not bot", inventory, replace("Bot", "User")},
		{"edited title", inventory, replace("Verify", "Changed")}, {"edited body", inventory, replace("Review this", "Changed")},
		{"unavailable", inventory, "{"}, {"partial detail", inventory, reply},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			client := &http.Client{Transport: rateLimitTransport(func(r *http.Request) (*http.Response, error) {
				path := r.URL.RequestURI()
				if r.Method != "GET" || !b.allows(path) {
					t.Fatal(r.Method, path)
				}
				h := http.Header{}
				data := tc.list
				switch {
				case reads == 0 && path == index:
					if tc.name == "paginated" {
						h.Set("Link", "<next>; rel=next")
					}
				case reads == 1 && path == detail && tc.pr != "":
					data = tc.pr
					if tc.name == "partial detail" {
						h.Set("Link", "<next>; rel=next")
					}
				default:
					t.Fatal("unexpected read", path)
				}
				reads++
				return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			got, err := pub.finishTrialOpen(t.Context(), &probe{client: client, origin: "https://example.invalid"}, request, trialOpenReply{}, trialWriteOutcome(clean, lost))
			if tc.name == "exact" {
				if err != nil || got.Pull != want || !got.Reconciled || reads != 2 {
					t.Fatal(got, err, reads)
				}
			} else if err == nil || got != (TrialOpenResult{}) {
				t.Fatal(got, err)
			}
		})
	}
}
