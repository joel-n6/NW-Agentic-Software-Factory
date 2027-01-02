package github

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// TrialTask is a data-only request. The pilot never runs repository code.
type TrialTask struct {
	File      string `json:"file"`
	Paragraph string `json:"append_paragraph"`
}

var paragraph = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 ,.'()-]{10,198}\.$`)

func taskFromIssue(raw, dir string) (TrialTask, error) {
	var t TrialTask
	if json.Unmarshal([]byte(raw), &t, json.RejectUnknownMembers(true)) != nil || !contracts.ValidProposalPath(dir) || !strings.HasPrefix(dir, "docs/") ||
		!contracts.ValidProposalPath(t.File) || !strings.HasPrefix(t.File, dir+"/") || !strings.HasSuffix(t.File, ".md") || !paragraph.MatchString(t.Paragraph) {
		return TrialTask{}, hostedHold("unsupported trial criteria")
	}
	return t, nil
}

func readTrialTask(ctx context.Context, p *probe, t DelegatedTarget) (TrialTask, error) {
	body, err := readTrustedIssue(ctx, p, t)
	if err != nil {
		return TrialTask{}, err
	}
	if t.Journey != nil {
		if !t.journeyReady() {
			return TrialTask{}, hostedHold("invalid journey")
		}
		return TrialTask{File: contracts.JourneyFile}, nil
	}
	return taskFromIssue(body, t.Directory)
}

func readTrustedIssue(ctx context.Context, p *probe, t DelegatedTarget) (string, error) {
	var issue struct {
		Number uint64     `json:"number"`
		User   appAccount `json:"user"`
		State  string     `json:"state"`
		Body   string     `json:"body"`
		PR     *struct{}  `json:"pull_request"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d", t.Repository.Owner, t.Repository.Name, t.Issue)
	if _, why := p.get(ctx, path, &issue); why != "" || issue.PR != nil || issue.Number != t.Issue || issue.State != "open" || issue.User.Type != "User" || issue.User.ID != t.Submitter.ID || issue.User.Login != t.Submitter.Login || strings.TrimSpace(issue.Body) == "" || contracts.SHA256([]byte(issue.Body)) != t.Criteria {
		return "", hostedHold("issue or trusted submitter changed")
	}
	return issue.Body, nil
}

func trialBlob(ctx context.Context, p *probe, root, file, sha string) (string, string, error) {
	var b struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		SHA      string `json:"sha"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		Size     int    `json:"size"`
	}
	if _, why := p.get(ctx, root+"/contents/"+file+"?ref="+sha, &b); why != "" || b.Type != "file" || b.Path != file || b.Encoding != "base64" || !revision.MatchString(b.SHA) || b.Size < 1 || b.Size > 32768 {
		return "", "", hostedHold("file unavailable")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(b.Content)
	if err != nil || len(data) != b.Size || strings.ContainsRune(string(data), 0) {
		return "", "", hostedHold("invalid file content")
	}
	return string(data), b.SHA, nil
}

// AcceptTrial independently compares the two Git trees and both immutable
// blobs. A clean CI status or a builder-supplied diff cannot establish acceptance.
func AcceptTrial(ctx context.Context, t DelegatedTarget) (string, error) {
	r, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || r.root != "/repos/"+t.Repository.Owner+"/"+t.Repository.Name {
		return "", hostedHold("signed-in acceptance reader required")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return acceptTrial(ctx, &probe{client: client, origin: apiOrigin}, t)
}

type trialEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
}

func trialTree(ctx context.Context, p *probe, root, sha string) (map[string]trialEntry, error) {
	var tree struct {
		Truncated *bool        `json:"truncated"`
		Entries   []trialEntry `json:"tree"`
	}
	if _, why := p.get(ctx, root+"/git/trees/"+sha+"?recursive=1", &tree); why != "" || !appFalse(tree.Truncated) || len(tree.Entries) == 0 {
		return nil, hostedHold("incomplete Git tree")
	}
	out := map[string]trialEntry{}
	for _, e := range tree.Entries {
		if e.Path == "" || !revision.MatchString(e.SHA) || out[e.Path].Path != "" {
			return nil, hostedHold("invalid Git tree")
		}
		if e.Type == "tree" && e.Mode == "040000" {
			continue
		}
		out[e.Path] = e
	}
	return out, nil
}

func compareTrialTree(file string, base, head map[string]trialEntry) error {
	prior, next := base[file], head[file]
	if len(base) != len(head) || prior.Type != "blob" || next.Type != "blob" || prior.Mode != "100644" || next.Mode != "100644" || prior.SHA == next.SHA {
		return hostedHold("trial change differs from issue")
	}
	for name, v := range base {
		if name != file && head[name] != v {
			return hostedHold("unrequested change")
		}
	}
	return nil
}

func compareTrial(task TrialTask, base, head map[string]trialEntry, before, after string) error {
	if !strings.HasSuffix(before, "\n") || strings.Contains(before, task.Paragraph) || !strings.HasPrefix(after, before) || strings.TrimPrefix(after, before) != "\n"+task.Paragraph+"\n" {
		return hostedHold("trial change differs from issue")
	}
	return compareTrialTree(task.File, base, head)
}

func acceptTrial(ctx context.Context, p *probe, t DelegatedTarget) (string, error) {
	confirm := func() error { return confirmOpenReviewPull(ctx, p, t.Repository, t.Branch, t.Strategy, t.Pull) }
	if err := confirm(); err != nil {
		return "", err
	}
	task, err := readTrialTask(ctx, p, t)
	if err != nil {
		return "", err
	}
	root := "/repos/" + t.Repository.Owner + "/" + t.Repository.Name
	var detail struct {
		Author  appAccount `json:"user"`
		Commits int        `json:"commits"`
		Files   int        `json:"changed_files"`
	}
	if _, why := p.get(ctx, fmt.Sprintf("%s/pulls/%d", root, t.Pull.PullNumber), &detail); why != "" || detail.Author.Type != "Bot" || detail.Author.ID != t.PublisherBotID || detail.Commits != 1 || detail.Files != 1 {
		return "", hostedHold("unexpected candidate origin or extent")
	}
	base, err := trialTree(ctx, p, root, t.Pull.Base)
	if err != nil {
		return "", err
	}
	head, err := trialTree(ctx, p, root, t.Pull.Head)
	if err != nil {
		return "", err
	}
	before, b, err := trialBlob(ctx, p, root, task.File, t.Pull.Base)
	if err != nil {
		return "", err
	}
	after, h, err := trialBlob(ctx, p, root, task.File, t.Pull.Head)
	if err != nil {
		return "", err
	}
	if b != base[task.File].SHA || h != head[task.File].SHA {
		return "", hostedHold("tree and blob readback disagree")
	}
	if t.Journey != nil {
		if !t.journeyReady() || compareTrialTree(task.File, base, head) != nil || !validJourneyAppend(before, after) || confirm() != nil {
			return "", hostedHold("unverified journey append")
		}
		return JourneyReport(t.Pull, after)
	}
	if err = compareTrial(task, base, head, before, after); err != nil {
		return "", err
	}
	if err = confirm(); err != nil {
		return "", err
	}
	return contracts.Digest(struct {
		Verifier, Criteria, Before, After string
		Pull                              contracts.ReviewPullIdentity
	}{"markdown-append-v1", t.Criteria, b, h, t.Pull})
}
