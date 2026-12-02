package workflows_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestAdmissionSharesOneChildAcrossConcurrentAndCompletedDuplicates(t *testing.T) {
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	e, manifest := fixtureInputs("repo-a", store.Root, time.Minute)
	env := testEnvironment(e)
	registerActivity(env, e.EvidenceRoot, store)
	var childStarts int
	env.SetOnChildWorkflowStartedListener(func(*workflow.Info, workflow.Context, converter.EncodedValues) {
		childStarts++
	})
	var first, concurrent, completed, conflicting, otherRepo updateResult
	env.RegisterDelayedCallback(func() {
		update(env, "initial", manifest, &first)
		update(env, "concurrent", manifest, &concurrent)
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		update(env, "completed", manifest, &completed)
		mutated := manifest
		mutated.Message = "A changed payload cannot reuse this submission."
		update(env, "conflicting", mutated, &conflicting)
		mutated = manifest
		mutated.Scope.RepositoryID = "repo-b"
		update(env, "cross-scope", mutated, &otherRepo)
	}, 30*time.Second)
	executeAdmission(t, env, e)

	if childStarts != 1 {
		t.Fatalf("got %d child starts, want one under all retries", childStarts)
	}
	admitted := status(t, env, manifest)
	if admitted.Run.RunID == "" || admitted.State != "SUCCEEDED" {
		t.Fatalf("admitted work did not succeed: %+v", admitted)
	}
	for _, result := range []updateResult{first, concurrent, completed} {
		if !result.called || result.err != nil || result.admission.Run.WorkflowID != admitted.Run.WorkflowID ||
			(result.admission.Run.RunID != "" && result.admission.Run.RunID != admitted.Run.RunID) {
			t.Fatalf("identical update did not resolve to the original child: %+v", result)
		}
	}
	if completed.admission.Run != admitted.Run || completed.admission.State != "SUCCEEDED" {
		t.Fatalf("completed replay did not return the original terminal result: %+v", completed)
	}
	verifyUpdateCode(t, conflicting, contracts.CodeConflict)
	verifyUpdateCode(t, otherRepo, contracts.CodeConflict)
	doc, err := store.Read(t.Context(), admitted)
	if err != nil || doc.Scope != manifest.Scope || doc.Message != manifest.Message || doc.Run != admitted.Run {
		t.Fatalf("incorrect evidence for admitted child: %+v, %v", doc, err)
	}
}

func TestAdmissionClosesToNewSubmissionsAtExpiryAndDrainsAcceptedChild(t *testing.T) {
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	e, manifest := fixtureInputs("repo-a", store.Root, 4*time.Second)
	manifest.DelaySeconds = 10
	env := testEnvironment(e)
	registerActivity(env, e.EvidenceRoot, store)

	var first, expired updateResult
	env.RegisterDelayedCallback(func() { update(env, "initial", manifest, &first) }, time.Second)
	env.RegisterDelayedCallback(func() {
		other := manifest
		other.SubmissionID = "too-late"
		update(env, "expired", other, &expired)
	}, 5*time.Second)
	executeAdmission(t, env, e)

	verifyUpdateCode(t, expired, contracts.CodeExpired)
	if !first.called || first.err != nil {
		t.Fatalf("submission inside the epoch was rejected: %+v", first)
	}
	if got := status(t, env, manifest); got.State != "SUCCEEDED" {
		t.Fatalf("work accepted inside the epoch did not drain: %+v", got)
	}
}

func TestRepositoryPairPassesThroughOneEvidenceRoot(t *testing.T) {
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	run := func(repo string) contracts.Admission {
		t.Helper()
		e, manifest := fixtureInputs(repo, store.Root, time.Minute)
		env := testEnvironment(e)
		registerActivity(env, e.EvidenceRoot, store)
		var result updateResult
		env.RegisterDelayedCallback(func() { update(env, "initial", manifest, &result) }, time.Second)
		executeAdmission(t, env, e)
		if !result.called || result.err != nil {
			t.Fatalf("submit %s: %+v", repo, result)
		}
		got := status(t, env, manifest)
		doc, err := store.Read(t.Context(), got)
		if err != nil || doc.Scope != e.Scope || doc.Run != got.Run {
			t.Fatalf("read evidence for %s: %+v, %v", repo, doc, err)
		}
		return got
	}

	a, b := run("repo-a"), run("repo-b")
	if a.TaskID != b.TaskID || a.SubmissionID != b.SubmissionID ||
		a.Run.WorkflowID == b.Run.WorkflowID || a.Artifact.RelativePath == b.Artifact.RelativePath {
		t.Fatalf("colliding local IDs did not produce independent results: %+v, %+v", a, b)
	}
	scopeSwap := a
	scopeSwap.Artifact = b.Artifact
	if _, err := store.Read(t.Context(), scopeSwap); err == nil {
		t.Fatal("scope A accepted repository B's evidence receipt")
	}
}

func TestAdmissionRejectsNewIdentityAtCapacity(t *testing.T) {
	e, manifest := fixtureInputs("repo-a", "/fixtures/evidence", time.Minute)
	env := testEnvironment(e)
	env.RegisterActivityWithOptions(func(context.Context, contracts.EvidenceWrite) (contracts.Artifact, error) {
		return contracts.Artifact{RelativePath: "synthetic.json", SHA256: contracts.SHA256([]byte("synthetic")), Size: 9}, nil
	}, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	results := make([]updateResult, contracts.MaxAdmissions+1)
	env.RegisterDelayedCallback(func() {
		for i := range results {
			m := manifest
			m.SubmissionID = fmt.Sprintf("submission-%d", i)
			update(env, fmt.Sprintf("request-%d", i), m, &results[i])
		}
	}, time.Second)
	executeAdmission(t, env, e)

	var page workflows.AdmissionListResult
	encoded, err := env.QueryWorkflow(workflows.AdmissionListQuery, "")
	if err != nil || encoded.Get(&page) != nil || len(page.Items) != contracts.OperatorPageSize || page.NextAfter != page.Items[len(page.Items)-1].Manifest.SubmissionID {
		t.Fatalf("expected a bounded admission page and cursor: %+v, %v", page, err)
	}
	firstPage := page
	encoded, err = env.QueryWorkflow(workflows.AdmissionListQuery, firstPage.NextAfter)
	page = workflows.AdmissionListResult{}
	if err != nil || encoded.Get(&page) != nil || len(page.Items) != contracts.OperatorPageSize || page.Items[0].Manifest.SubmissionID <= firstPage.NextAfter {
		t.Fatalf("expected a disjoint ordered second admission page: %+v, %v", page, err)
	}

	var accepted, rejected int
	for _, result := range results {
		if result.called && result.err == nil {
			accepted++
			continue
		}
		verifyUpdateCode(t, result, contracts.CodeInvalid)
		rejected++
	}
	if accepted != contracts.MaxAdmissions || rejected != 1 {
		t.Fatalf("admission cap did not limit new submissions: accepted=%d, rejected=%d", accepted, rejected)
	}
}

func TestEvidenceActivityRetryReconcilesPublishedBytes(t *testing.T) {
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	e, manifest := fixtureInputs("repo-a", store.Root, time.Minute)
	env := testEnvironment(e)
	writer := &lostReplyWriter{Store: store}
	registerActivity(env, e.EvidenceRoot, writer)

	var result updateResult
	env.RegisterDelayedCallback(func() { update(env, "initial", manifest, &result) }, time.Second)
	executeAdmission(t, env, e)

	admitted := status(t, env, manifest)
	if !result.called || result.err != nil || admitted.State != "SUCCEEDED" ||
		admitted.Artifact == nil || writer.attempts.Load() != 2 {
		t.Fatalf("lost receipt did not retry to success: %+v, admission=%+v, attempts=%d", result, admitted, writer.attempts.Load())
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(store.Root, filepath.FromSlash(admitted.Artifact.RelativePath))))
	if err != nil || len(entries) != 1 {
		t.Fatalf("retry did not converge on one artifact: entries=%v, err=%v", entries, err)
	}
}

func TestWorkerRejectsEvidenceForDifferentStore(t *testing.T) {
	admittedRoot := filepath.Join(t.TempDir(), "admitted")
	wrongStore := evidence.Store{Root: filepath.Join(t.TempDir(), "wrong")}
	e, manifest := fixtureInputs("repo-a", admittedRoot, time.Minute)
	env := testEnvironment(e)
	registerActivity(env, wrongStore.Root, wrongStore)

	var result updateResult
	env.RegisterDelayedCallback(func() { update(env, "initial", manifest, &result) }, time.Second)
	executeAdmission(t, env, e)

	got := status(t, env, manifest)
	if got.State != "FAILED" || got.Artifact != nil {
		t.Fatalf("worker using the wrong store should fail without an evidence receipt: %+v", got)
	}
	for _, dir := range []string{admittedRoot, wrongStore.Root} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("misrouted activity wrote evidence: %v", err)
		}
	}
}

type lostReplyWriter struct {
	evidence.Store
	attempts atomic.Int32
}

func (writer *lostReplyWriter) Write(ctx context.Context, doc contracts.EvidenceDocument) (contracts.Artifact, error) {
	receipt, err := writer.Store.Write(ctx, doc)
	if writer.attempts.Add(1) == 1 && err == nil {
		return contracts.Artifact{}, contracts.Reject(contracts.CodeEvidenceLost, "simulated lost evidence reply")
	}
	return receipt, err
}

func fixtureInputs(repo, evidenceRoot string, window time.Duration) (contracts.Enrollment, contracts.Manifest) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	e := contracts.Enrollment{
		SchemaVersion:   contracts.Version,
		Scope:           contracts.Scope{ProjectID: "project-a", RepositoryID: repo, SourceID: "native"},
		EpochID:         "epoch-1",
		IssuedAt:        now.Add(-time.Minute),
		ExpiresAt:       now.Add(window),
		RepositoryPath:  "/fixtures/" + repo,
		BaseRevision:    "opaque-revision",
		TemporalAddress: "127.0.0.1:7233",
		Namespace:       "default",
		TaskQueue:       contracts.ExpectedTaskQueue(evidenceRoot),
		EvidenceRoot:    evidenceRoot,
	}
	return e, contracts.Manifest{
		SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: e.EpochID,
		TaskID: "same-task", SubmissionID: "same-submission", IssuedAt: now, BaseRevision: e.BaseRevision,
		Message: "fixture result", DelaySeconds: 5,
	}
}

func testEnvironment(e contracts.Enrollment) *testsuite.TestWorkflowEnvironment {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(10 * time.Second)
	env.SetStartTime(e.IssuedAt.Add(time.Minute))
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: e.WorkflowID(), TaskQueue: e.TaskQueue})
	env.RegisterWorkflowWithOptions(workflows.Fixture, workflow.RegisterOptions{Name: workflows.FixtureWorkflow})
	return env
}

func registerActivity(env *testsuite.TestWorkflowEnvironment, evidenceRoot string, writer activities.EvidenceWriter) {
	act := activities.Activities{Store: writer, EvidenceRoot: evidenceRoot}
	env.RegisterActivityWithOptions(act.WriteEvidence, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
}

func executeAdmission(t *testing.T, env *testsuite.TestWorkflowEnvironment, e contracts.Enrollment) {
	t.Helper()
	env.ExecuteWorkflow(workflows.Admission, workflows.EnrollmentInput{Enrollment: e, NamespaceID: "fixture-namespace"})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

type updateResult struct {
	called    bool
	admission contracts.Admission
	err       error
}

func update(env *testsuite.TestWorkflowEnvironment, id string, m contracts.Manifest, result *updateResult) {
	env.UpdateWorkflow(workflows.SubmitUpdate, id, &testsuite.TestUpdateCallback{
		OnReject: func(err error) { result.called, result.err = true, err },
		OnComplete: func(value any, err error) {
			result.called, result.err = true, err
			if err != nil {
				return
			}
			admission, ok := value.(contracts.Admission)
			if !ok {
				result.err = fmt.Errorf("unexpected update response type %T", value)
				return
			}
			result.admission = admission
		},
	}, m)
}

func status(t *testing.T, env *testsuite.TestWorkflowEnvironment, m contracts.Manifest) contracts.Admission {
	t.Helper()
	value, err := env.QueryWorkflow(workflows.StatusQuery, m)
	if err != nil {
		t.Fatal(err)
	}
	var got workflows.StatusResult
	if err := value.Get(&got); err != nil {
		t.Fatal(err)
	}
	if got.Error != nil {
		t.Fatal(got.Error)
	}
	return got.Admission
}

func verifyUpdateCode(t *testing.T, result updateResult, code string) {
	t.Helper()
	var app *temporal.ApplicationError
	if !result.called || !errors.As(result.err, &app) || app.Type() != code {
		t.Fatalf("got %+v, want rejection %s", result, code)
	}
}
