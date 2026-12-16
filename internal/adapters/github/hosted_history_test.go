package github

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestSummaryHistory(t *testing.T) {
	id := contracts.ReviewPullIdentity{PullNumber: 3, Head: headSHA}
	full := "fixture/example"
	body := func(status string) string {
		return fmt.Sprintf(summaryMarker+"\n"+`<!-- codex-review-state:v1 {"security_review":{"commit_sha":%q,"status":%q,"has_any_findings":null}} -->
<!-- codex-security-review:v1 {"headSha":%q,"repository":"fixture/example","pullRequestNumber":3,"status":%q} -->`, headSHA, status, headSHA, status)
	}
	at := func(s int) time.Time { return observedTime.Add(time.Duration(s) * time.Second) }
	done, running := body("completed"), body("running")
	summary := hostedEvent{NodeID: "node", URL: "url", Created: at(-171), Updated: at(297), Body: done}
	bot := historyActor{"chatgpt-codex-connector", connectorBot}
	for _, name := range []string{"valid", "ready restart", "tied first", "tied final", "tied finding", "reversed time", "boundary", "late", "missing original", "edited by user", "truncated", "unknown page", "wrong head", "findings", "changed final", "out of order", "other node", "other URL", "running", "wrong PR", "wrong author", "before receipt", "deleted edit", "missing creation"} {
		t.Run(name, func(t *testing.T) {
			h := commentHistory{ID: "node", URL: "url", Author: bot, Created: summary.Created, Updated: summary.Updated}
			more := false
			h.Edits.Page.More = &more
			e := []summaryEdit{{at(297), bot, done}, {at(108), bot, running}, {at(37), bot, running}, {at(36), bot, done}, {at(2), bot, done}, {at(-171), bot, running}}
			h.Edits.Nodes = e
			want := at(2)
			switch name {
			case "ready restart", "tied finding":
				e[2].At = e[3].At
				if name == "tied finding" {
					e[2].Body = strings.Replace(running, "null", "true", 1)
				}
			case "tied first":
				e[3].Body = running
				e[3].At = e[4].At
			case "tied final":
				e[1].At = e[0].At
			case "reversed time":
				e[2].At = e[3].At.Add(-time.Second)
			case "boundary", "late":
				want = at(60)
				e[4].At = want
				if name == "late" {
					e[4].At = want.Add(time.Nanosecond)
				}
				h.Edits.Nodes = []summaryEdit{e[0], e[1], e[4], e[5]}
			case "missing original":
				h.Edits.Nodes = []summaryEdit{e[0], e[1], e[2], e[5]}
			case "edited by user":
				e[1].Editor.ID++
			case "truncated":
				more = true
			case "unknown page":
				h.Edits.Page.More = nil
			case "wrong head":
				e[4].Body = strings.ReplaceAll(done, headSHA, newSHA)
			case "findings":
				e[3].Body = strings.Replace(done, "null", "true", 1)
			case "changed final":
				e[0].Body += " extra"
			case "out of order":
				e[2].At = e[1].At
			case "other node":
				h.ID += "2"
			case "other URL":
				h.URL += "2"
			case "running":
				e[0].Body = running
			case "wrong PR":
				e[3].Body = strings.Replace(done, "Number\":3", "Number\":4", 1)
			case "wrong author":
				h.Author.ID++
			case "before receipt":
				e[4].At = at(-1)
			case "deleted edit":
				e[3].Body = ""
			case "missing creation":
				h.Edits.Nodes = e[:5]
			}
			got, digest := h.match(summary, observedTime, full, id)
			if name == "valid" || name == "ready restart" || name == "boundary" {
				if !got.Equal(want) || !contracts.IsDigest(digest) {
					t.Fatalf("got %v, %s", got, digest)
				}
			} else if !got.IsZero() || digest != "" {
				t.Fatal("accepted inconsistent edit history")
			}
		})
	}
}
