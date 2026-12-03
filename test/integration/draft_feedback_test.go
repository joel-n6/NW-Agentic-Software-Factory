//go:build integration

package integration

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDraftFeedbackCLI(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	defer stop()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	controlCLI := filepath.Join(work, "factory")
	command(t, repo, "go", "build", "-o", controlCLI, "./cmd/factory")
	port := freePort(t)
	addr := net.JoinHostPort("127.0.0.1", port)
	start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), filepath.Join(work, "temporal"), port)
	temporal := dial(t, ctx, addr)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", addr,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	target := prepareRestoreDelivery(t, work, controlCLI, port, true)
	saved := completeRestoreDelivery(t, ctx, work, controlCLI, target)
	checkpoint := filepath.Join(work, "feedback-authoritative-checkpoint.json")
	write(t, checkpoint, saved)
	e := read[contracts.Enrollment](t, target.Enrollment)
	r := read[contracts.EnrollmentReceipt](t, target.Receipt)
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	beforeParent, beforeChild := history(t, ctx, temporal, parent), history(t, ctx, temporal, saved.Run)
	enrollmentSHA, _ := contracts.Digest(e)
	candidate := saved.Delivery.Call.Candidate
	draft := github.Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: enrollmentSHA,
		Owner: "fixture", Repository: "example", RepositoryID: 50, DraftNumber: 2, DraftID: 42, BaseBranch: "main",
		BaseSHA: e.BaseRevision, HeadRepositoryID: 50, HeadBranch: "candidate", HeadSHA: candidate,
		CheckName: "build", CheckAppID: 5, Deadline: time.Now().UTC().Add(time.Hour)}
	plan := filepath.Join(work, "draft.json")
	write(t, plan, draft)
	pull := fmt.Sprintf(`{"id":42,"number":2,"draft":true,"merged":false,"state":"open","base":{"ref":"main","sha":%q,"repo":{"id":50}},"head":{"ref":"candidate","sha":%q,"repo":{"id":50}}}`, e.BaseRevision, candidate)
	var mode atomic.Value
	mode.Store("")
	var requests atomic.Int32
	var reviewRequests atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected remote request")
		}
		const repoPath = "/repos/fixture/example"
		switch r.URL.Path {
		case repoPath:
			fmt.Fprint(w, `{"id":50,"full_name":"fixture/example"}`)
		case repoPath + "/pulls/2":
			fmt.Fprint(w, pull)
		case repoPath + "/pulls/2/reviews":
			reviewRequests.Add(1)
			if r.URL.Query().Get("per_page") != "50" || r.URL.Query().Get("page") != "1" {
				t.Errorf("unexpected review query %q", r.URL.RawQuery)
			}
			if mode.Load() == "success_with_review" {
				fmt.Fprintf(w, `[{"id":9007199254740995,"user":{"id":9007199254740997,"type":"User"},"submitted_at":%q,"pull_request_url":%q,"state":"CHANGES_REQUESTED","commit_id":%q,"body":"untrusted review text"}]`,
					draft.Deadline.Add(-2*time.Hour).Format(time.RFC3339Nano), "http://"+r.Host+repoPath+"/pulls/2", candidate)
				return
			}
			fmt.Fprint(w, "[]")
		case repoPath + "/commits/" + candidate + "/check-suites":
			fmt.Fprint(w, `{"total_count":1,"check_suites":[]}`)
		case repoPath + "/commits/" + candidate + "/check-runs":
			current := mode.Load().(string)
			if current == "missing" || current == "moved" {
				fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
				return
			}
			status, conclusion, completed := "completed", current, fmt.Sprintf("%q", time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano))
			if current == "success_with_review" {
				conclusion = "success"
			}
			if current == "waiting" {
				status, conclusion, completed = "waiting", "", "null"
			}
			fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":4,"app":{"id":5},"name":"build","head_sha":%q,"status":%q,"conclusion":%q,"completed_at":%s,"pull_requests":[%s]}]}`, candidate, status, conclusion, completed, pull)
		case repoPath + "/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, e.BaseRevision)
		case repoPath + "/git/ref/heads/candidate":
			sha := candidate
			if mode.Load() == "moved" {
				sha = e.BaseRevision
			}
			fmt.Fprintf(w, `{"ref":"refs/heads/candidate","object":{"type":"commit","sha":%q}}`, sha)
		default:
			t.Errorf("unexpected fixture path %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()

	// The production API origin stays fixed. The fixture compiles the real
	// command with a single test-only source overlay for its HTTP peer.
	read := filepath.Join(repo, "internal/adapters/github/observe.go")
	goCode, err := os.ReadFile(read)
	if err != nil {
		t.Fatal(err)
	}
	literal := `"https://api.github.com"`
	if strings.Count(string(goCode), literal) != 1 {
		t.Fatal("unexpected adapter origin declaration")
	}
	staged := filepath.Join(work, "local-observe.go")
	putDeliveryFixtureFile(t, staged, []byte(strings.Replace(string(goCode), literal, fmt.Sprintf("%q", mock.URL), 1)))
	settings := filepath.Join(work, "overlay.json")
	write(t, settings, map[string]map[string]string{"Replace": {read: staged}})
	fixtureCLI := filepath.Join(work, "factory-feedback")
	command(t, repo, "go", "build", "-overlay", settings, "-o", fixtureCLI, "./cmd/factory")

	args := []string{"draft-feedback", "--enrollment", target.Enrollment, "--receipt", target.Receipt, "--manifest", target.Manifest,
		"--checkpoint", checkpoint, "--candidate-root", filepath.Join(work, "candidates"), "--target", plan}
	for _, c := range []struct {
		input, output, next string
		reviews             bool
	}{
		{"failure", "check_failed", "inspect_check_failure", false},
		{"startup_failure", "check_setup_failure", "inspect_check_configuration", false},
		{"missing", "check_missing", "inspect_check_configuration", false},
		{"stale", "stale_check", "inspect_check_freshness", false},
		{"moved", "stale_candidate", "reconcile_draft_target", false},
		{"waiting", "protection_wait", "inspect_deployment_protection", false},
		{"action_required", "action_required", "inspect_required_action", false},
		{"success", "check_succeeded", "inspect_current_review", false},
		{"success_with_review", "check_succeeded", "inspect_review_changes", true},
	} {
		mode.Store(c.input)
		attempt := args
		if c.reviews {
			attempt = append(attempt, "--reviews")
		}
		beforeReviews := reviewRequests.Load()
		raw := command(t, work, fixtureCLI, attempt...)
		out := decode[github.Feedback](t, raw)
		if out.State != c.output || out.NextAction != c.next || out.Run != saved.Run ||
			out.HandoffEvidenceSHA256 != saved.Artifact.SHA256 || out.Observation.Target != draft {
			t.Fatalf("bad %s feedback: %+v", c.input, out)
		}
		if c.reviews {
			r := out.Observation.Reviews
			if r == nil || r.State != "changes_requested" || len(r.Exact) != 1 || r.Exact[0].ID != 9007199254740995 ||
				r.Exact[0].ReviewerID != 9007199254740997 || r.Exact[0].CommitSHA != candidate ||
				strings.Contains(string(raw), "untrusted review text") || reviewRequests.Load()-beforeReviews != 2 {
				t.Fatalf("unbound review feedback for %s: %+v", c.input, r)
			}
		} else if out.Observation.Reviews != nil || reviewRequests.Load() != beforeReviews {
			t.Fatalf("check-only feedback requested review data")
		}
		t.Logf("%s -> %s (%s), %d anonymous GETs", c.input, out.State, out.NextAction, out.Observation.APIRequests)
	}
	count := requests.Load()
	draft.HeadSHA = strings.Repeat("a", len(candidate))
	write(t, plan, draft)
	reject(t, work, contracts.CodeConflict, fixtureCLI, append(args, "--reviews")...)
	if requests.Load() != count {
		t.Fatal("foreign candidate was read remotely")
	}
	if !reflect.DeepEqual(beforeParent, history(t, ctx, temporal, parent)) ||
		!reflect.DeepEqual(beforeChild, history(t, ctx, temporal, saved.Run)) {
		t.Fatal("feedback mutated the completed delivery")
	}
	t.Logf("foreign head denied before remote access; exact owner handoff and histories unchanged")
}
