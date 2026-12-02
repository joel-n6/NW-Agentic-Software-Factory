package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

func TestBootstrapLostResponseReconcilesFromExactHistory(t *testing.T) {
	c, _ := testController(t)
	firstPath := filepath.Join(t.TempDir(), "first.json")
	temporal := &bootstrapClient{t: t, enrollment: c.enrollment, namespaceID: c.namespaceID}
	c.client = temporal

	_, err := c.Init(t.Context(), firstPath)
	expectCode(t, err, contracts.CodeUnknown)
	assertReceiptPending(t, firstPath)

	temporal.hasHistory = true
	secondPath := filepath.Join(t.TempDir(), "second.json")
	receipt, err := c.Init(t.Context(), secondPath)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.State != "ACTIVE" || receipt.RunID != fixtureRunID || temporal.starts != 1 ||
		len(temporal.describedRunIDs) != 1 || temporal.describedRunIDs[0] != "" || temporal.histories != 1 {
		t.Fatalf("lost response did not reconcile to the original execution: receipt=%+v, client=%+v", receipt, temporal)
	}
	stored, err := LoadReceipt(secondPath)
	if err != nil || stored != receipt {
		t.Fatalf("reconciled receipt was not persisted: %+v, %v", stored, err)
	}

	temporal.hasHistory = false
	thirdPath := filepath.Join(t.TempDir(), "third.json")
	_, err = c.Init(t.Context(), thirdPath)
	expectCode(t, err, contracts.CodeMissingLineage)
	if temporal.starts != 1 || len(temporal.describedRunIDs) != 2 || temporal.describedRunIDs[1] != fixtureRunID {
		t.Fatalf("missing active execution was replaced or looked up without its run ID: %+v", temporal)
	}
	assertReceiptPending(t, thirdPath)
}

func TestBootstrapPendingWithoutHistoryDoesNotStartAgain(t *testing.T) {
	c, _ := testController(t)
	temporal := &bootstrapClient{t: t, enrollment: c.enrollment, namespaceID: c.namespaceID}
	c.client = temporal

	_, err := c.Init(t.Context(), filepath.Join(t.TempDir(), "first.json"))
	expectCode(t, err, contracts.CodeUnknown)

	secondPath := filepath.Join(t.TempDir(), "different-output.json")
	_, err = c.Init(t.Context(), secondPath)
	expectCode(t, err, contracts.CodeMissingLineage)
	if temporal.starts != 1 || len(temporal.describedRunIDs) != 1 || temporal.histories != 0 {
		t.Fatalf("missing bootstrap history permitted another start: %+v", temporal)
	}
	assertReceiptPending(t, secondPath)
}

func TestBootstrapPendingWithDifferentHistoryIsRejected(t *testing.T) {
	c, _ := testController(t)
	temporal := &bootstrapClient{t: t, enrollment: c.enrollment, namespaceID: c.namespaceID}
	c.client = temporal

	path := filepath.Join(t.TempDir(), "receipt.json")
	_, err := c.Init(t.Context(), path)
	expectCode(t, err, contracts.CodeUnknown)

	temporal.hasHistory = true
	temporal.alterHistory = true
	_, err = c.Init(t.Context(), path)
	expectCode(t, err, contracts.CodeConflict)
	if temporal.starts != 1 || temporal.histories != 1 {
		t.Fatalf("conflicting bootstrap history permitted replacement: %+v", temporal)
	}
	assertReceiptPending(t, path)
}

func TestBootstrapRejectsReceiptInReservedStateDirectory(t *testing.T) {
	c, _ := testController(t)
	dir := filepath.Join(c.enrollment.EvidenceRoot, "enrollments")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// The client is nil. This output path must be rejected before any start.
	path := filepath.Join(dir, c.enrollment.WorkflowID()+".json")
	_, err := c.Init(t.Context(), path)
	expectCode(t, err, contracts.CodeInvalid)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected receipt reserved enrollment state: entries=%v, err=%v", entries, err)
	}
}

func TestSubmissionRejectsBeforeTemporalCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   string
		mutate func(*Controller, *contracts.EnrollmentReceipt)
	}{
		{"expired identity", contracts.CodeExpired, func(c *Controller, _ *contracts.EnrollmentReceipt) {
			c.now = func() time.Time { return c.enrollment.ExpiresAt }
		}},
		{"different namespace", contracts.CodeConflict, func(_ *Controller, r *contracts.EnrollmentReceipt) {
			r.NamespaceID = "other-namespace-id"
		}},
		{"different enrolled configuration", contracts.CodeConflict, func(c *Controller, r *contracts.EnrollmentReceipt) {
			other := c.enrollment
			other.BaseRevision = "different-base"
			r.EnrollmentDigest, _ = contracts.Digest(other)
		}},
		{"previous scope", contracts.CodeConflict, func(c *Controller, r *contracts.EnrollmentReceipt) {
			other := c.enrollment
			other.Scope.RepositoryID = "repo-b"
			r.WorkflowID = other.WorkflowID()
		}},
		{"pending bootstrap", contracts.CodeMissingLineage, func(_ *Controller, r *contracts.EnrollmentReceipt) {
			r.State, r.RunID = "PENDING", ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, manifest := testController(t)
			digest, err := contracts.Digest(c.enrollment)
			if err != nil {
				t.Fatal(err)
			}
			r := contracts.EnrollmentReceipt{
				SchemaVersion: contracts.Version, EnrollmentDigest: digest, NamespaceID: c.namespaceID,
				WorkflowID: c.enrollment.WorkflowID(), RunID: fixtureRunID, State: "ACTIVE",
			}
			tc.mutate(c, &r)
			// The client is intentionally nil. Rejections must not contact Temporal.
			_, err = c.Submit(t.Context(), r, manifest)
			expectCode(t, err, tc.code)
		})
	}
}

func TestLocalValidationDoesNotUseAmbientGitRouting(t *testing.T) {
	pair := testRepositories(t)
	enrollment, err := LoadEnrollment(pair.Repositories[0].Enrollment)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(pair.Repositories[1].Repository, ".git"))
	t.Setenv("GIT_WORK_TREE", pair.Repositories[1].Repository)
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(t.TempDir(), "objects"))
	if err := ValidateLocal(t.Context(), enrollment); err != nil {
		t.Fatalf("existing enrolled repository was redirected by ambient Git settings: %v", err)
	}
}

func TestLocalValidationRejectsEvidenceWorktreeAndDirectoryAlias(t *testing.T) {
	pair := testRepositories(t)
	enrollment, err := LoadEnrollment(pair.Repositories[0].Enrollment)
	if err != nil {
		t.Fatal(err)
	}
	aliasParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(aliasParent, "evidence-alias")
	if err := os.Symlink(enrollment.EvidenceRoot, alias); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(aliasParent, "evidence-regular-file")
	if err := os.WriteFile(file, []byte("existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(aliasParent, "evidence-shared")
	if err := os.Mkdir(shared, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		root string
	}{
		{"other Git worktree", filepath.Join(pair.Repositories[1].Repository, "nested", "evidence")},
		{"symlink alias", alias},
		{"existing regular file", file},
		{"existing shared directory", shared},
		{"noncanonical suffix", enrollment.EvidenceRoot + string(filepath.Separator)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := enrollment
			e.EvidenceRoot, e.TaskQueue = tc.root, contracts.ExpectedTaskQueue(tc.root)
			expectCode(t, ValidateLocal(t.Context(), e), contracts.CodeInvalid)
		})
	}
}

const fixtureRunID = "fixture-run-id"

type bootstrapClient struct {
	client.Client
	t               *testing.T
	enrollment      contracts.Enrollment
	namespaceID     string
	installationID  string
	starts          int
	describedRunIDs []string
	histories       int
	hasHistory      bool
	alterHistory    bool
}

func (s *bootstrapClient) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, name any, args ...any) (client.WorkflowRun, error) {
	s.starts++
	if options.ID != s.enrollment.WorkflowID() ||
		options.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE ||
		options.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL ||
		name != workflows.AdmissionWorkflow {
		s.t.Fatalf("unexpected bootstrap start: %+v, %v", options, name)
	}
	assertReceiptPending(s.t, filepath.Join(s.enrollment.EvidenceRoot, "enrollments", options.ID+".json"))
	return nil, serviceerror.NewUnavailable("bootstrap reply was lost")
}

func (s *bootstrapClient) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if workflowID != s.enrollment.WorkflowID() {
		s.t.Fatalf("described unexpected workflow %q", workflowID)
	}
	s.describedRunIDs = append(s.describedRunIDs, runID)
	if !s.hasHistory {
		return nil, serviceerror.NewNotFound("history absent")
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Execution: &common.WorkflowExecution{WorkflowId: workflowID, RunId: fixtureRunID},
		},
	}, nil
}

func (s *bootstrapClient) GetWorkflowHistory(_ context.Context, workflowID, runID string, _ bool, _ enums.HistoryEventFilterType) client.HistoryEventIterator {
	s.histories++
	if workflowID != s.enrollment.WorkflowID() || runID != fixtureRunID {
		s.t.Fatalf("history requested for wrong execution: %q, %q", workflowID, runID)
	}
	historyEnrollment := s.enrollment
	if s.alterHistory {
		historyEnrollment.BaseRevision = "unrelated-revision"
	}
	payload, err := converter.GetDefaultDataConverter().ToPayloads(workflows.EnrollmentInput{
		Enrollment: historyEnrollment, NamespaceID: s.namespaceID, InstallationID: s.installationID,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return &eventIterator{event: &history.HistoryEvent{
		Attributes: &history.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &history.WorkflowExecutionStartedEventAttributes{
				WorkflowType: &common.WorkflowType{Name: workflows.AdmissionWorkflow}, Input: payload,
			},
		},
	}}
}

type eventIterator struct{ event *history.HistoryEvent }

func (e *eventIterator) HasNext() bool { return e.event != nil }
func (e *eventIterator) Next() (*history.HistoryEvent, error) {
	event := e.event
	e.event = nil
	return event, nil
}

func testController(t *testing.T) (*Controller, contracts.Manifest) {
	t.Helper()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(temp, "evidence")
	e := contracts.Enrollment{
		SchemaVersion: contracts.Version,
		Scope: contracts.Scope{
			ProjectID: "fixture-project", RepositoryID: "repo-a", SourceID: "native",
		},
		EpochID: "epoch-1", IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour),
		RepositoryPath: filepath.Join(filepath.Dir(root), "repo-a"),
		BaseRevision:   "opaque-base-revision", TemporalAddress: "127.0.0.1:7233",
		Namespace: "default", TaskQueue: contracts.ExpectedTaskQueue(root), EvidenceRoot: root,
	}
	m := contracts.Manifest{
		SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: e.EpochID,
		TaskID: "task-1", SubmissionID: "submission-1", IssuedAt: now, BaseRevision: e.BaseRevision,
	}
	return &Controller{enrollment: e, namespaceID: "namespace-id", now: func() time.Time { return now }}, m
}

func testRepositories(t *testing.T) fixture.Pair {
	t.Helper()
	pair, err := fixture.Create(t.Context(), fixture.Options{
		Directory: filepath.Join(t.TempDir(), "targets"), ProjectMode: "shared",
		ObjectFormat: "sha256", Port: fixture.DefaultPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func assertReceiptPending(t *testing.T, path string) {
	t.Helper()
	receipt, err := LoadReceipt(path)
	if err != nil || receipt.State != "PENDING" || receipt.RunID != "" {
		t.Fatalf("expected durable pending receipt, got %+v, %v", receipt, err)
	}
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("got %v, want error code %s", err, code)
	}
}
