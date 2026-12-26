//go:build integration

package integration

import (
	"context"
	"errors"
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
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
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
	ports := chooseTemporalFixturePorts(t)
	port := ports.grpc
	addr := net.JoinHostPort("127.0.0.1", port)
	startTemporal(t, ctx, repo, filepath.Join(work, "temporal"), ports)
	temporal := dial(t, ctx, addr)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", addr,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	target := prepareRestoreDelivery(t, work, controlCLI, port, true)
	manifest := read[contracts.Manifest](t, target.Manifest)
	manifest.SourceURI = "https://github.com/fixture/example/issues/7"
	write(t, target.Manifest, manifest)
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
	marker := contracts.SHA256([]byte("feedback recovery marker"))
	var inventory atomic.Int32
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
		case repoPath + "/pulls":
			inventory.Add(1)
			if r.URL.Query().Get("head") != "fixture:candidate" || r.URL.Query().Get("state") != "all" {
				t.Error("unscoped lookup")
			}
			if mode.Load() == "lost" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprint(w, `[{"number":2,"id":42}]`)
		case repoPath + "/pulls/2":
			tag := marker
			if mode.Load() == "wrong_marker" {
				tag = "different"
			}
			fmt.Fprintf(w, `%s,"user":{"id":7,"type":"Bot"},"body":"<!-- factory-draft-intent: %s -->"}`, strings.TrimSuffix(pull, "}"), tag)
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
	var failure github.Feedback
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
		if c.input == "failure" {
			failure = out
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
	t.Run("recover-original-intent", func(t *testing.T) {
		intent := github.DraftIntent{SchemaVersion: contracts.Version, Target: draft, AppBotID: 7, Marker: marker}
		intent.Target.DraftNumber, intent.Target.DraftID = 0, 0
		intent.Target.Deadline = time.Now().UTC().Add(-time.Hour)
		path := filepath.Join(work, "intent.json")
		save := func() string {
			write(t, path, intent)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return contracts.SHA256(b)
		}
		pin := save()
		base := args[: len(args)-2 : len(args)-2]
		recovery := append(base, "--intent", path, "--intent-sha256", pin, "--reviews")
		lookup := filepath.Join(work, "discovery.json")
		discover := intent.Target
		discover.Deadline = draft.Deadline
		write(t, lookup, discover)
		for _, tc := range []struct {
			mode, next         string
			retained, feedback bool
		}{
			{"lost", "reconcile_original_intent", false, false},
			{"wrong_marker", "reconcile_original_intent", false, false},
			{"moved", "reconcile_original_intent", false, false},
			{"discovery_only", "supply_observation_target", false, false},
			{"missing", "inspect_check_configuration", false, true},
			{"success_with_review", "inspect_review_changes", false, true},
			{"success_with_review", "inspect_review_changes", true, true},
		} {
			mode.Store(tc.mode)
			argv := recovery
			if tc.retained {
				argv = append(argv, "--target", plan)
			} else if tc.feedback {
				argv = append(argv, "--target", lookup)
			}
			before, reads := inventory.Load(), reviewRequests.Load()
			out := decode[struct {
				Run            contracts.RunRef           `json:"run"`
				IntentSHA256   string                     `json:"intent_sha256"`
				Handoff        string                     `json:"handoff_evidence_sha256"`
				SchemaVersion  int                        `json:"schema_version"`
				Reconciliation github.DraftReconciliation `json:"reconciliation"`
				Feedback       *github.Feedback           `json:"feedback"`
				Correction     struct {
					Signal  string `json:"feedback_status"`
					Limit   string `json:"limit_status"`
					Attempt int    `json:"build_attempt"`
				} `json:"correction"`
				Next string `json:"next_action"`
			}](t, command(t, work, fixtureCLI, argv...))
			if out.Run != saved.Run || out.Handoff != saved.Artifact.SHA256 || out.IntentSHA256 != pin || out.Reconciliation.Target != intent.Target || out.Next != tc.next || (out.Feedback != nil) != tc.feedback || tc.retained != (inventory.Load() == before) {
				t.Fatalf("bad %s recovery: %+v", tc.mode, out)
			}
			if tc.feedback && out.Feedback.Observation.Target != draft {
				t.Fatal("lost observation deadline or discovered identity")
			}
			signal := "draft_unconfirmed"
			switch tc.mode {
			case "success_with_review":
				signal = "inspect_exact_change_request"
			case "missing":
				signal = "no_confirmed_correction_signal"
			}
			if out.Correction.Signal != signal || out.Correction.Attempt != saved.Delivery.Call.Attempt || out.Correction.Limit != "outside_installed_public_task" {
				t.Fatalf("%s: incorrect correction guidance: %+v", tc.mode, out.Correction)
			}
			if !tc.feedback && reads != reviewRequests.Load() {
				t.Fatal("unconfirmed identity reached review lookup")
			}
			if tc.feedback && (out.Feedback.Observation.Target.DraftID != 42 || out.Feedback.Observation.Target.DraftNumber != 2 || out.Feedback.Run != saved.Run) {
				t.Fatal("lost exact draft identity")
			}
		}
		before := requests.Load()
		reject(t, work, contracts.CodeInvalid, fixtureCLI, append(recovery, "--workflow-pair", plan)...)
		paired := append(args, "--intent", path, "--intent-sha256", pin, "--workflow-pair", plan, "--workflow-pair-sha256", pin)
		reject(t, work, contracts.CodeConflict, fixtureCLI, paired...)
		reject(t, work, contracts.CodeConflict, fixtureCLI, append(recovery, "--read-gh", fixtureCLI, "--read-gh-sha256", pin)...)
		intent.Target.CheckName = "other"
		changed := save()
		reject(t, work, contracts.CodeConflict, fixtureCLI, recovery...)
		reject(t, work, contracts.CodeConflict, fixtureCLI, append(args, "--intent", path, "--intent-sha256", changed)...)
		intent.RepairParentSHA = candidate
		reject(t, work, contracts.CodeConflict, fixtureCLI, append(base, "--intent", path, "--intent-sha256", save())...)
		if requests.Load() != before {
			t.Fatal("mismatched intent reached GitHub")
		}
	})
	count := requests.Load()
	draft.HeadSHA = strings.Repeat("a", len(candidate))
	write(t, plan, draft)
	reject(t, work, contracts.CodeConflict, fixtureCLI, append(args, "--reviews")...)
	if requests.Load() != count {
		t.Fatal("foreign candidate was read remotely")
	}
	t.Run("closed-delivery-decisions", func(t *testing.T) {
		checkClosedDraftDecisions(t, ctx, work, controlCLI, e, r, target, manifest, saved, failure)
	})
	if requests.Load() != count {
		t.Fatal("terminal review or replay contacted GitHub")
	}
	if !reflect.DeepEqual(beforeParent, history(t, ctx, temporal, parent)) ||
		!reflect.DeepEqual(beforeChild, history(t, ctx, temporal, saved.Run)) {
		t.Fatal("feedback mutated the completed delivery")
	}
	t.Logf("foreign head denied before remote access; exact owner handoff and histories unchanged")
}

func checkClosedDraftDecisions(t *testing.T, ctx context.Context, work, factory string, e contracts.Enrollment,
	r contracts.EnrollmentReceipt, target fixture.Target, m contracts.Manifest, handoff contracts.Admission, feedback github.Feedback) {
	t.Helper()
	if feedback.Observation.Check == nil || feedback.Observation.Check.HeadSHA != handoff.Delivery.Call.Candidate ||
		feedback.HandoffEvidenceSHA256 != handoff.Artifact.SHA256 || feedback.State != "check_failed" {
		t.Fatalf("expected the failed check bound to the exact handoff: %+v", feedback)
	}
	c, err := control.Open(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	poller, stop := context.WithCancel(ctx)
	worker := make(chan error, 1)
	runner := &completedDeliveryRunner{}
	go func() { worker <- c.ServeDelivery(poller, e.Delivery.ConfigSHA256, runner) }()
	defer func() {
		stop()
		if err := <-worker; err != nil {
			t.Error(err)
		}
		if runner.calls.Load() != 0 {
			t.Error("a decision on the closed run started a delivery activity")
		}
	}()
	until(t, ctx, 10*time.Second, "the poller to read the original completed handoff", func() bool {
		query, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		status, err := c.Status(query, r, m)
		return err == nil && reflect.DeepEqual(status, handoff)
	})
	dir, err := os.MkdirTemp("", "f18-review-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "o")
	server, err := operator.Bind(ctx, socket, func(call context.Context, uid uint32, req operator.Request) (contracts.Admission, error) {
		return c.SubmitOperatorReview(call, r, req.Manifest, req.RunID, uid, *req.Review)
	})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve() }()
	defer func() {
		if err := errors.Join(server.Close(), <-served); err != nil {
			t.Error(err)
		}
	}()
	decision := *handoff.Delivery.Call.Decision
	approval := filepath.Join(work, "original-review.json")
	write(t, approval, contracts.OperatorReview{Decision: decision, Findings: restoreReviewFindings})
	reviewArgs := func(action, manifest, review string) []string {
		return []string{"operator", action, "--socket", socket, "--manifest", manifest, "--run-id", handoff.Run.RunID, "--review", review}
	}
	retry := command(t, work, factory, reviewArgs(contracts.DeliveryApprove, target.Manifest, approval)...)
	if result := decode[contracts.Admission](t, retry); !reflect.DeepEqual(result, handoff) {
		t.Fatalf("replayed accepted approval differs from the original handoff: %+v", result)
	}
	review := filepath.Join(work, "fresh-draft-review.json")
	findings := "The synthetic owner inspected the exact failed draft check for this candidate."
	decision.ID, decision.Action = "draft-repair", contracts.DeliveryRepair
	decision.FindingsSHA256 = contracts.SHA256([]byte(findings))
	write(t, review, contracts.OperatorReview{Decision: decision, Findings: findings})
	changedSource := filepath.Join(work, "other-source.json")
	other := m
	other.SourceURI = "https://github.com/fixture/example/issues/8"
	write(t, changedSource, other)
	reject(t, work, contracts.CodeConflict, factory, reviewArgs(contracts.DeliveryRepair, changedSource, review)...)
	raw, err := invoke(ctx, work, factory, reviewArgs(contracts.DeliveryRepair, target.Manifest, review)...)
	if err == nil {
		t.Fatalf("fresh decision unexpectedly reopened a completed handoff: %s", raw)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	refused := decode[contracts.Error](t, []byte(lines[len(lines)-1]))
	if refused.Code != contracts.CodeConflict || refused.Message != contracts.ErrDeliveryHandoffComplete.Error() {
		t.Fatalf("fresh decision did not report the verified terminal handoff: %v", refused)
	}
	if err := (evidence.Store{Root: e.EvidenceRoot}).VerifyReview(ctx, handoff, *handoff.Delivery.Call.Decision); err != nil {
		t.Fatal("fresh decision changed the original review:", err)
	}
}

type completedDeliveryRunner struct{ calls atomic.Int32 }

func (r *completedDeliveryRunner) Advance(context.Context, contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	r.calls.Add(1)
	return contracts.DeliveryStageResult{}, contracts.Reject(contracts.CodeConflict, "completed delivery must not start an activity")
}
