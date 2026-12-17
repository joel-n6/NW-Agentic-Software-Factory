package github

import (
	"context"
	"regexp"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// This is a fixed read of the summary node returned by the scoped REST
// timeline. Never accept a caller-supplied query, node or edit history.
const summaryQuery = `query($id:ID!){
 node(id:$id){... on IssueComment{
 id url createdAt updatedAt author{login ... on Bot{databaseId}}
 userContentEdits(first:32){pageInfo{hasNextPage}
 nodes{editedAt editor{login ... on Bot{databaseId}} diff}}
 }}}`

var commentNodeID = regexp.MustCompile("^[A-Za-z0-9_=-]{1,128}$")

type historyActor struct {
	Login string `json:"login"`
	ID    uint64 `json:"databaseId"`
}

type summaryEdit struct {
	At     time.Time    `json:"editedAt"`
	Editor historyActor `json:"editor"`
	Body   string       `json:"diff"`
}

type commentHistory struct {
	ID      string       `json:"id"`
	URL     string       `json:"url"`
	Created time.Time    `json:"createdAt"`
	Updated time.Time    `json:"updatedAt"`
	Author  historyActor `json:"author"`
	Edits   struct {
		Page struct {
			More *bool `json:"hasNextPage"`
		} `json:"pageInfo"`
		Nodes []summaryEdit `json:"nodes"`
	} `json:"userContentEdits"`
}

func originalCompletion(ctx context.Context, summary hostedEvent, receipt time.Time, full string, id contracts.ReviewPullIdentity) (time.Time, string) {
	r, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || r.root != "/repos/"+full || !commentNodeID.MatchString(summary.NodeID) {
		return time.Time{}, ""
	}
	var reply struct {
		Errors []any `json:"errors"`
		Data   struct {
			Node commentHistory `json:"node"`
		} `json:"data"`
	}
	if r.service != nil {
		if _, why := r.service.read(ctx, readMessage{Node: summary.NodeID}, &reply); why != "" || len(reply.Errors) != 0 {
			return time.Time{}, ""
		}
		return reply.Data.Node.match(summary, receipt, full, id)
	}
	cmd := r.api(ctx, "--hostname", "github.com", "graphql", "--include", "-H", "Cache-Control: no-cache", "-f", "query="+summaryQuery, "-f", "id="+summary.NodeID)
	var capture boundedAttestationOutput
	cmd.Stdout = &capture
	if runVerifierProcess(ctx, cmd) != nil || capture.overflow || ctx.Err() != nil {
		return time.Time{}, ""
	}
	if _, why := decodeReviewRead(capture.data.Bytes(), &reply); why != "" || len(reply.Errors) != 0 {
		return time.Time{}, ""
	}
	return reply.Data.Node.match(summary, receipt, full, id)
}

// Pair only the FIRST transition from running to completed. A later
// completion must never reset freshness or hide contradictory evidence.
func (h commentHistory) match(summary hostedEvent, receipt time.Time, full string, id contracts.ReviewPullIdentity) (time.Time, string) {
	edits := h.Edits.Nodes
	if h.ID == "" || h.ID != summary.NodeID || h.URL != summary.URL || h.Author != (historyActor{"chatgpt-codex-connector", connectorBot}) ||
		!h.Created.Equal(summary.Created) || !h.Updated.Equal(summary.Updated) || h.Edits.Page.More == nil || *h.Edits.Page.More ||
		len(edits) < 2 || len(edits) > 32 || !edits[len(edits)-1].At.Equal(h.Created) || !edits[0].At.Equal(h.Updated) ||
		edits[0].Body != summary.Body || !matchesSummary(summary.Body, full, id, "completed") {
		return time.Time{}, ""
	}
	var previous, first time.Time
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		// GitHub timestamps can tie when marking a draft ready restarts
		// both reviews. Only tolerate a completed -> running pair strictly
		// between the proven original completion and the final update.
		restart := e.At.Equal(previous) && !first.IsZero() && e.At.After(first) && e.At.Before(h.Updated) &&
			matchesSummary(edits[i+1].Body, full, id, "completed") && matchesSummary(e.Body, full, id, "running")
		if e.Editor != h.Author || (!e.At.After(previous) && !restart) {
			return time.Time{}, ""
		}
		if matchesSummary(e.Body, full, id, "completed") {
			if first.IsZero() {
				if previous.IsZero() || previous.After(receipt) || e.At.Before(receipt) || e.At.Sub(receipt) > time.Minute {
					return time.Time{}, ""
				}
				first = e.At
			}
		} else if !matchesSummary(e.Body, full, id, "running") {
			return time.Time{}, ""
		}
		previous = e.At
	}
	digest, err := contracts.Digest(edits)
	if err != nil || first.IsZero() {
		return time.Time{}, ""
	}
	return first, digest
}
