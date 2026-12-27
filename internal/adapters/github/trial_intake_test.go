package github

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type trialRequests struct {
	replies bytes.Buffer
	routes  map[string]any
	reads   int
}

func (r *trialRequests) Write(data []byte) (int, error) {
	var msg readMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return 0, err
	}
	result, ok := r.routes[msg.Path]
	if !ok || msg.Node != "" {
		return 0, fmt.Errorf("unexpected read %s", msg.Path)
	}
	r.reads++
	return len(data), json.NewEncoder(&r.replies).Encode(map[string]any{"Data": result})
}

func (*trialRequests) Close() error { return nil }

// Drive both publisher entry points through the service reader protocol.
// A valid input stops at the first request for a publisher credential.
func TestTrialIntakeBeforePublisherAccess(t *testing.T) {
	b := readerFixture()
	profiles := contracts.ReviewProfiles{Solo: true, Code: contracts.ReviewCheck{Name: "Codex code review", AppID: 42}, Security: contracts.ReviewCheck{Name: "Codex Security", AppID: 42}}
	var checks []map[string]any
	for _, c := range delegatedChecks(profiles) {
		checks = append(checks, map[string]any{"context": c.Name, "integration_id": c.AppID})
	}
	rules := []map[string]any{
		{"type": "pull_request", "parameters": map[string]any{"required_approving_review_count": 0, "require_last_push_approval": false, "required_review_thread_resolution": true}},
		{"type": "required_status_checks", "parameters": map[string]any{"strict_required_status_checks_policy": true, "required_status_checks": checks}},
	}
	const body = `{"file":"docs/trials/unattended.md","append_paragraph":"Add one paragraph."}`
	regular := trialEntry{Path: TrialFile, Type: "blob", Mode: "100644", SHA: headSHA}
	for _, tc := range []struct {
		name   string
		entry  trialEntry
		change func(map[string]any)
	}{
		{"valid", regular, nil},
		{"executable", trialEntry{TrialFile, "blob", "100755", headSHA}, nil},
		{"symbolic link", trialEntry{TrialFile, "blob", "120000", headSHA}, nil},
		{"missing mode", trialEntry{TrialFile, "blob", "", headSHA}, nil},
		{"unexpected type", trialEntry{TrialFile, "commit", "100644", headSHA}, nil},
		{"wrong file", trialEntry{"docs/trials/other.md", "blob", "100644", headSHA}, nil},
		{"mismatched blob", trialEntry{TrialFile, "blob", "100644", baseSHA}, nil},
		{"different author", regular, func(i map[string]any) { i["user"].(map[string]any)["id"] = 99 }},
		{"renamed account", regular, func(i map[string]any) { i["user"].(map[string]any)["login"] = "another" }},
		{"bot", regular, func(i map[string]any) { i["user"].(map[string]any)["type"] = "Bot" }},
		{"edited criteria", regular, func(i map[string]any) { i["body"] = body + " " }},
		{"closed", regular, func(i map[string]any) { i["state"] = "closed" }},
		{"pull request", regular, func(i map[string]any) { i["pull_request"] = map[string]any{} }},
		{"wrong number", regular, func(i map[string]any) { i["number"] = b.Issue + 1 }},
	} {
		for _, stage := range []string{"admission", "publication"} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				issue := map[string]any{"number": b.Issue, "user": map[string]any{"id": 7, "type": "User", "login": "submitter"}, "state": "open", "body": body}
				if tc.change != nil {
					tc.change(issue)
				}
				root := "/repos/fixture/example"
				branch := url.PathEscape(TrialBase)
				requests := trialRequests{routes: map[string]any{
					root + "/rules/branches/" + branch + "?per_page=100": rules,
					root + "/branches/" + branch:                         map[string]any{"protected": true, "commit": map[string]string{"sha": baseSHA}},
					fmt.Sprintf("%s/issues/%d", root, b.Issue):           issue,
					root + "/git/trees/" + baseSHA + "?recursive=1":      map[string]any{"truncated": false, "tree": []trialEntry{tc.entry}},
					root + "/contents/" + TrialFile + "?ref=" + baseSHA:  map[string]any{"type": "file", "path": TrialFile, "sha": headSHA, "encoding": "base64", "content": "QS4K", "size": 3},
				}}
				pipe := &readPipe{send: &requests, recv: bufio.NewReader(&requests.replies), output: io.NopCloser(&requests.replies)}
				calls := 0
				pub := TrialPublisher{Target: DelegatedTarget{
					Repository: b.Repository, Branch: TrialBase, Directory: "docs/trials",
					Issue: b.Issue, Strategy: "merge", PublisherBotID: 2,
					Submitter: contracts.GitHubReviewer{ID: 7, Login: "submitter"},
					Criteria:  contracts.SHA256([]byte(body)), Profiles: profiles, Pull: contracts.ReviewPullIdentity{Base: baseSHA},
				},
					Installation: AppInstallationTarget{AppID: 11},
					Guard:        func(context.Context) error { return nil },
					JWT:          func(uint64) (io.Reader, error) { calls++; return nil, errors.New("fixture stops before mint") },
					Reserve:      func(TrialWriteIntent) error { t.Fatal("unexpected write intent"); return nil },
				}
				ctx := context.WithValue(t.Context(), reviewReadKey{}, reviewReader{root: pub.root(), service: pipe})
				var err error
				if stage == "admission" {
					err = pub.CheckAdmission(ctx)
				} else {
					_, err = pub.OpenTrial(ctx)
				}
				want := 0
				if tc.name == "valid" {
					want = 1
				}
				if err == nil || calls != want {
					t.Fatalf("publisher credential requests %d, want %d, result %v, reads %d", calls, want, err, requests.reads)
				}
				if tc.change != nil && requests.reads != 3 {
					t.Fatalf("expected hold at issue read, got %d", requests.reads)
				}
			})
		}
	}
}
