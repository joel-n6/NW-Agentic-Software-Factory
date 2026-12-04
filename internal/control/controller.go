// Package control validates trusted enrollment and routes operator commands to
// existing Temporal histories. It never replaces missing admission lineage.
package control

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/grpc"
)

type Controller struct {
	client       client.Client
	enrollment   contracts.Enrollment
	namespaceID  string
	installation *Installation
	now          func() time.Time
}

// Open uses the trusted operator's loopback evaluation server. Its TCP
// administration stays within that trust boundary even with an operator socket.
func Open(ctx context.Context, e contracts.Enrollment) (*Controller, error) {
	return OpenInstalled(ctx, e, nil, false)
}

// OpenInstalled selects the owner-verified installation for this process.
// enroll permits Init to reserve a new claim after verifying inputs.
func OpenInstalled(ctx context.Context, e contracts.Enrollment, installation *Installation, enroll bool) (*Controller, error) {
	if err := ValidateForInstallation(ctx, e, installation); err != nil {
		return nil, err
	}
	c, err := dialTemporal(ctx, e)
	if err != nil {
		return nil, err
	}
	namespace, err := describeNamespace(ctx, c, e.Namespace)
	if err != nil {
		c.Close()
		return nil, err
	}
	controller := &Controller{client: c, enrollment: e, namespaceID: namespace.id, installation: installation, now: time.Now}
	if !enroll {
		if err := controller.requireOwnership(ctx); err != nil {
			c.Close()
			return nil, err
		}
	}
	return controller, nil
}

func temporalLoopback(address string) (host, port string, err error) {
	host, port, err = net.SplitHostPort(address)
	if err != nil || port == "" || (host != "127.0.0.1" && host != "::1" && host != "localhost") {
		return "", "", contracts.Reject(contracts.CodeInvalid, "fixture Temporal address must use loopback and an explicit port")
	}
	return host, port, nil
}

func dialTemporal(ctx context.Context, e contracts.Enrollment) (client.Client, error) {
	host, port, err := temporalLoopback(e.TemporalAddress)
	if err != nil {
		return nil, err
	}
	destinations := []string{e.TemporalAddress}
	if host == "localhost" {
		// Use the two loopback literals without depending on the host's name
		// configuration. Either address may be the server's only listener.
		destinations = []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	}
	dial := grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		var failures error
		dialer := net.Dialer{}
		for _, destination := range destinations {
			conn, err := dialer.DialContext(ctx, "tcp", destination)
			if err == nil {
				return conn, nil
			}
			failures = errors.Join(failures, err)
		}
		return nil, failures
	})
	// A passthrough target avoids DNS. The dialer uses only the validated
	// enrollment's local destinations and does not consult proxy settings.
	c, err := client.DialContext(ctx, client.Options{
		HostPort: "passthrough:///loopback-temporal", Namespace: e.Namespace,
		ConnectionOptions: client.ConnectionOptions{DialOptions: []grpc.DialOption{dial}},
		Logger:            log.NewStructuredLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))),
	})
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeUnknown, "cannot connect to the evaluation Temporal server", err)
	}
	return c, nil
}

type namespaceObservation struct {
	id        string
	retention time.Duration
}

func describeNamespace(ctx context.Context, c client.Client, name string) (namespaceObservation, error) {
	ns, err := c.WorkflowService().DescribeNamespace(ctx, &workflowservice.DescribeNamespaceRequest{Namespace: name})
	if err != nil {
		return namespaceObservation{}, contracts.WithCause(contracts.CodeUnknown, "cannot verify Temporal namespace", err)
	}
	info := ns.GetNamespaceInfo()
	retention := ns.GetConfig().GetWorkflowExecutionRetentionTtl().AsDuration()
	if info.GetId() == "" || info.GetState() != enums.NAMESPACE_STATE_REGISTERED || retention < contracts.MinRetention {
		return namespaceObservation{}, contracts.Reject(contracts.CodeInvalid, "registered namespace with at least 72 hours of retention is required")
	}
	return namespaceObservation{id: info.GetId(), retention: retention}, nil
}

func (c *Controller) Close() { c.client.Close() }

// ValidateLocal checks actual Git identity rather than trusting a path or ref alias.
func ValidateLocal(ctx context.Context, e contracts.Enrollment) error {
	return ValidateForInstallation(ctx, e, nil)
}

func ValidateForInstallation(ctx context.Context, e contracts.Enrollment, installation *Installation) error {
	gitBin := "git"
	if installation != nil {
		gitBin = installedGit
	}
	if err := e.Validate(e.IssuedAt); err != nil {
		return err
	}
	if _, _, err := temporalLoopback(e.TemporalAddress); err != nil {
		return err
	}
	if !filepath.IsAbs(e.RepositoryPath) || !filepath.IsAbs(e.EvidenceRoot) || filepath.Clean(e.EvidenceRoot) == string(filepath.Separator) {
		return contracts.Reject(contracts.CodeInvalid, "repository and evidence roots must be explicit absolute paths")
	}
	repo, err := filepath.EvalSymlinks(e.RepositoryPath)
	if err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "repository path cannot be resolved", err)
	}
	root, err := gitWith(ctx, gitBin, repo, "rev-parse", "--show-toplevel")
	if err != nil || root != repo {
		return contracts.Reject(contracts.CodeInvalid, "repository path must resolve to the enrolled Git root")
	}
	if installation != nil && (nested(installation.root, repo) || nested(repo, installation.root)) {
		return contracts.Reject(contracts.CodeInvalid, "worktree and installation roots must be separate")
	}
	base, err := gitWith(ctx, gitBin, repo, "rev-parse", "--verify", "--end-of-options", e.BaseRevision+"^{commit}")
	if err != nil || base != e.BaseRevision {
		return contracts.Reject(contracts.CodeConflict, "enrollment must pin a full existing commit object ID")
	}
	// Paths can be symlinked by the platform (for example /tmp on macOS). Resolve
	// the existing evidence ancestor before checking for repository overlap.
	ancestor, suffix := filepath.Clean(e.EvidenceRoot), ""
	for {
		resolved, err := filepath.EvalSymlinks(ancestor)
		if err == nil {
			if suffix == "" {
				info, err := os.Lstat(e.EvidenceRoot)
				if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
					return contracts.Reject(contracts.CodeInvalid, "existing evidence root must be a private directory")
				}
			}
			if _, gitErr := gitWith(ctx, gitBin, resolved, "rev-parse", "--git-dir"); gitErr == nil {
				return contracts.Reject(contracts.CodeInvalid, "evidence must be outside every Git worktree")
			}
			dest := filepath.Join(resolved, suffix)
			if dest != e.EvidenceRoot {
				return contracts.Reject(contracts.CodeInvalid, "evidence root must use its canonical absolute path")
			}
			if nested(repo, dest) || nested(dest, repo) {
				return contracts.Reject(contracts.CodeInvalid, "evidence root must be outside and separate from the target repository")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return contracts.WithCause(contracts.CodeInvalid, "evidence ancestor cannot be resolved", err)
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return contracts.Reject(contracts.CodeInvalid, "evidence ancestor is missing")
		}
		suffix, ancestor = filepath.Join(filepath.Base(ancestor), suffix), parent
	}
	return nil
}

func nested(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	return gitWith(ctx, "git", repo, args...)
}

func gitWith(ctx context.Context, binary, repo string, args ...string) (string, error) {
	return gitWithTempDir(ctx, binary, repo, "", args...)
}

func gitWithTempDir(ctx context.Context, binary, repo, tempDir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, append([]string{"-C", repo}, args...)...)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GIT_") && (tempDir == "" || !strings.HasPrefix(item, "TMPDIR=")) {
			cmd.Env = append(cmd.Env, item)
		}
	}
	if tempDir != "" {
		cmd.Env = append(cmd.Env, "TMPDIR="+tempDir)
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (c *Controller) installationID() string {
	if c.installation == nil {
		return ""
	}
	return c.installation.ID
}

func (c *Controller) taskQueue() string {
	return c.enrollment.PollQueue(c.installationID())
}

func (c *Controller) requireOwnership(ctx context.Context) error {
	if c.installation == nil {
		return nil
	}
	_, err := c.installation.own(ctx, c.enrollment, c.namespaceID, false)
	return err
}

func (c *Controller) checkReceipt(r contracts.EnrollmentReceipt, allowPending bool) error {
	digest, err := contracts.Digest(c.enrollment)
	if err != nil {
		return err
	}
	if r.SchemaVersion != contracts.Version || r.EnrollmentDigest != digest || r.NamespaceID != c.namespaceID || r.InstallationID != c.installationID() || r.WorkflowID != c.enrollment.WorkflowID() {
		return contracts.Reject(contracts.CodeConflict, "receipt does not match enrolled scope, configuration, or namespace")
	}
	if r.State == "ACTIVE" && r.RunID != "" {
		return nil
	}
	if allowPending && r.State == "PENDING" && r.RunID == "" {
		return nil
	}
	return contracts.Reject(contracts.CodeMissingLineage, "enrollment start is not confirmed; reconcile enrollment before submitting")
}

func (c *Controller) verifyEnrollment(ctx context.Context, r contracts.EnrollmentReceipt) (string, error) {
	if err := c.checkReceipt(r, true); err != nil {
		return "", err
	}
	if err := c.requireOwnership(ctx); err != nil {
		return "", err
	}
	// Empty RunID is allowed ONLY to reconcile the already persisted bootstrap
	// intent. Submission never uses an unpinned run or Update-With-Start.
	desc, err := c.client.DescribeWorkflowExecution(ctx, r.WorkflowID, r.RunID)
	if err != nil {
		return "", lineageError(err)
	}
	runID := desc.GetWorkflowExecutionInfo().GetExecution().GetRunId()
	if runID == "" || (r.RunID != "" && r.RunID != runID) {
		return "", contracts.Reject(contracts.CodeMissingLineage, "enrollment run identity changed")
	}
	var in workflows.EnrollmentInput
	if err := c.firstInput(ctx, r.WorkflowID, runID, workflows.AdmissionWorkflow, &in); err != nil {
		return "", err
	}
	digest, err := contracts.Digest(in.Enrollment)
	if err != nil || digest != r.EnrollmentDigest || in.NamespaceID != r.NamespaceID || in.InstallationID != r.InstallationID {
		return "", contracts.Reject(contracts.CodeConflict, "existing enrollment history has different immutable input")
	}
	return runID, nil
}

func (c *Controller) firstInput(ctx context.Context, workflowID, runID, name string, out any, parent ...contracts.RunRef) error {
	history := c.client.GetWorkflowHistory(ctx, workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	if !history.HasNext() {
		return contracts.Reject(contracts.CodeMissingLineage, "required workflow history is absent")
	}
	event, err := history.Next()
	if err != nil {
		return lineageError(err)
	}
	start := event.GetWorkflowExecutionStartedEventAttributes()
	if start == nil || start.GetWorkflowType().GetName() != name || start.GetContinuedExecutionRunId() != "" {
		return contracts.Reject(contracts.CodeMissingLineage, "workflow lineage is not the admitted initial run")
	}
	if c.installation != nil && start.GetTaskQueue().GetName() != c.taskQueue() {
		return contracts.Reject(contracts.CodeConflict, "history uses a different installed queue")
	}
	if len(parent) != 0 {
		actual := start.GetParentWorkflowExecution()
		if actual.GetWorkflowId() != parent[0].WorkflowID || actual.GetRunId() != parent[0].RunID {
			return contracts.Reject(contracts.CodeConflict, "child is not bound to the verified admission generation")
		}
	}
	if err := converter.GetDefaultDataConverter().FromPayloads(start.Input, out); err != nil {
		return contracts.WithCause(contracts.CodeMissingLineage, "cannot decode pinned workflow input", err)
	}
	return nil
}

func lineageError(err error) error {
	var missing *serviceerror.NotFound
	if errors.As(err, &missing) {
		return contracts.WithCause(contracts.CodeMissingLineage, "pinned workflow history is missing; automatic replacement is forbidden", err)
	}
	return contracts.WithCause(contracts.CodeUnknown, "cannot verify workflow lineage; retry inspection without a new identity", err)
}

func (c *Controller) Init(ctx context.Context, path string) (contracts.EnrollmentReceipt, error) {
	e := c.enrollment
	if err := e.Validate(c.now().UTC()); err != nil {
		return contracts.EnrollmentReceipt{}, err
	}
	digest, err := contracts.Digest(e)
	if err != nil {
		return contracts.EnrollmentReceipt{}, err
	}
	r := contracts.EnrollmentReceipt{SchemaVersion: contracts.Version, EnrollmentDigest: digest, NamespaceID: c.namespaceID, InstallationID: c.installationID(), WorkflowID: e.WorkflowID(), State: "PENDING"}
	// The caller's receipt is a copy. The immutable bootstrap intent has one
	// canonical path per enrollment, so choosing another output path cannot
	// turn missing Temporal history into permission to start again.
	intentDir := filepath.Join(e.EvidenceRoot, "enrollments")
	outputPath, err := filepath.Abs(path)
	if err != nil {
		return r, err
	}
	outputParent, err := filepath.EvalSymlinks(filepath.Dir(outputPath))
	if err != nil {
		return r, contracts.WithCause(contracts.CodeInvalid, "receipt parent must already exist", err)
	}
	path = filepath.Join(outputParent, filepath.Base(outputPath))
	if nested(intentDir, path) {
		return r, contracts.Reject(contracts.CodeInvalid, "receipt output cannot use the reserved enrollment state directory")
	}
	gitBin := "git"
	if c.installation != nil {
		gitBin = installedGit
		if nested(c.installation.root, path) {
			return r, contracts.Reject(contracts.CodeInvalid, "receipt must be outside the private installation")
		}
	}
	if _, err := gitWith(ctx, gitBin, outputParent, "rev-parse", "--git-dir"); err == nil {
		return r, contracts.Reject(contracts.CodeInvalid, "receipt must be outside Git worktrees")
	}
	canonical := filepath.Join(intentDir, e.WorkflowID()+".json")
	if c.installation != nil {
		// Reserve ownership before any caller receipt or Temporal start. If local
		// intent already exists, missing ownership cannot be replaced.
		_, canonErr := os.Lstat(canonical)
		_, receiptErr := os.Lstat(path)
		allowNew := errors.Is(canonErr, os.ErrNotExist) && errors.Is(receiptErr, os.ErrNotExist)
		fresh, err := c.installation.own(ctx, e, c.namespaceID, allowNew)
		if err != nil {
			return r, err
		}
		if !fresh && canonErr != nil {
			return r, contracts.Reject(contracts.CodeMissingLineage, "existing ownership has no canonical bootstrap intent; reconcile without starting a replacement")
		}
	}
	for _, dir := range []string{e.EvidenceRoot, intentDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return r, err
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return r, contracts.Reject(contracts.CodeInvalid, "bootstrap state must be a private directory without symlinks")
		}
	}
	// Reserve and validate the output path before any start or overwrite.
	outputCreated, err := createIntent(path, r)
	if err != nil {
		return r, err
	}
	if !outputCreated {
		prior, err := LoadReceipt(path)
		if err != nil {
			return r, err
		}
		if err := c.checkReceipt(prior, true); err != nil {
			return r, err
		}
		if _, err := os.Stat(canonical); err != nil {
			return r, contracts.Reject(contracts.CodeMissingLineage, "canonical bootstrap intent is missing")
		}
	}
	created, err := createIntent(canonical, r)
	if err != nil {
		return r, contracts.WithCause(contracts.CodeUnknown, "cannot persist bootstrap intent; keep any receipt for reconciliation", err)
	}
	if !created {
		r, err = LoadReceipt(canonical)
		if err != nil {
			return r, err
		}
		// An existing intent only permits readback, even if the first process died
		// before its RPC. No history is not proof that nothing ever happened.
		r.RunID, err = c.verifyEnrollment(ctx, r)
	} else {
		var run client.WorkflowRun
		workflowTimeout := e.ExpiresAt.Sub(c.now().UTC()) + 5*time.Minute
		if e.Worker != nil {
			// The epoch closes to new submissions on schedule. Existing
			// unconfirmed launches retain their admission and reconcile later.
			workflowTimeout = 0
		}
		run, err = c.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: r.WorkflowID, TaskQueue: c.taskQueue(),
			WorkflowIDReusePolicy:                    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			WorkflowIDConflictPolicy:                 enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL,
			WorkflowExecutionErrorWhenAlreadyStarted: true,
			WorkflowExecutionTimeout:                 workflowTimeout},
			workflows.AdmissionWorkflow, workflows.EnrollmentInput{Enrollment: e, NamespaceID: c.namespaceID, InstallationID: c.installationID()})
		if err == nil {
			r.RunID = run.GetRunID()
		} else {
			var duplicate *serviceerror.WorkflowExecutionAlreadyStarted
			if errors.As(err, &duplicate) {
				r.RunID, err = c.verifyEnrollment(ctx, r)
			}
		}
	}
	if err != nil {
		return r, lineageErrorUnlessCoded(err)
	}
	r.State = "ACTIVE"
	if err := saveReceipt(canonical, r); err != nil {
		return r, contracts.WithCause(contracts.CodeUnknown, "cannot save canonical enrollment receipt; reconcile existing intent", err)
	}
	if err := saveReceipt(path, r); err != nil {
		return r, contracts.WithCause(contracts.CodeUnknown, "enrollment started but its receipt could not be saved; reconcile the existing intent", err)
	}
	return r, nil
}

func lineageErrorUnlessCoded(err error) error {
	var coded *contracts.Error
	if errors.As(err, &coded) {
		return err
	}
	return lineageError(err)
}

func (c *Controller) Submit(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest) (contracts.Admission, error) {
	if err := m.Validate(c.enrollment, c.now().UTC()); err != nil {
		return contracts.Admission{}, err
	}
	if err := c.checkReceipt(r, false); err != nil {
		return contracts.Admission{}, err
	}
	if _, err := c.verifyEnrollment(ctx, r); err != nil {
		return contracts.Admission{}, err
	}
	// Bind UpdateID to the complete canonical request, not just submission ID.
	// Exact retries need no new Update history; different input still reaches the
	// ledger's conflict check. Status below verifies the live result and digest.
	digest, err := contracts.Digest(m)
	if err != nil {
		return contracts.Admission{}, err
	}
	handle, err := c.client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{UpdateID: "fixture-submit-" + digest, WorkflowID: r.WorkflowID, RunID: r.RunID,
		FirstExecutionRunID: r.RunID, UpdateName: workflows.SubmitUpdate, Args: []any{m}, WaitForStage: client.WorkflowUpdateStageCompleted})
	var admission contracts.Admission
	if err == nil {
		err = handle.Get(ctx, &admission)
	}
	if err != nil {
		var app *temporal.ApplicationError
		if errors.As(err, &app) {
			return admission, contracts.Reject(app.Type(), app.Message())
		}
		return admission, lineageError(err)
	}
	// Inspect current state and child lineage, including on completed replay.
	return c.Status(ctx, r, m)
}

func (c *Controller) Status(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest) (contracts.Admission, error) {
	if err := m.Validate(c.enrollment, m.IssuedAt); err != nil {
		return contracts.Admission{}, err
	}
	if err := c.checkReceipt(r, false); err != nil {
		return contracts.Admission{}, err
	}
	if _, err := c.verifyEnrollment(ctx, r); err != nil {
		return contracts.Admission{}, err
	}
	value, err := c.client.QueryWorkflow(ctx, r.WorkflowID, r.RunID, workflows.StatusQuery, m)
	if err != nil {
		return contracts.Admission{}, lineageError(err)
	}
	var result workflows.StatusResult
	if err := value.Get(&result); err != nil {
		return contracts.Admission{}, contracts.WithCause(contracts.CodeUnknown, "invalid status response", err)
	}
	if result.Error != nil {
		return contracts.Admission{}, result.Error
	}
	if result.Admission.DraftRepair != nil {
		return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "submission status returned a different child")
	}
	return c.readAdmission(ctx, r, m, result.Admission)
}

func (c *Controller) readAdmission(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, a contracts.Admission) (contracts.Admission, error) {
	digest, _ := contracts.Digest(m)
	if !matchesAdmission(m, a, digest) {
		return a, contracts.Reject(contracts.CodeConflict, "status does not match the requested task and scope")
	}
	if a.Run.RunID != "" {
		var input contracts.FixtureInput
		name := workflows.FixtureWorkflow
		if m.ExecuteWorker {
			name = workflows.ProcessFixtureWorkflow
		} else if m.DeliverCandidate {
			name = workflows.DeliveryWorkflow
		}
		parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
		if err := c.firstInput(ctx, a.Run.WorkflowID, a.Run.RunID, name, &input, parent); err != nil {
			return a, err
		}
		actual, err := contracts.Digest(input)
		expectedInput := contracts.FixtureInput{Enrollment: c.enrollment, Manifest: m, RequestDigest: digest, InstallationID: c.installationID(), DraftRepair: a.DraftRepair}
		if m.ExecuteWorker || m.DeliverCandidate {
			expectedInput.Admission = &parent
		}
		expected, _ := contracts.Digest(expectedInput)
		if err != nil || actual != expected {
			return a, contracts.Reject(contracts.CodeConflict, "child history has different admitted input")
		}
		if m.ExecuteWorker {
			if err := c.readProcess(ctx, input, &a); err != nil {
				return a, err
			}
		} else if m.DeliverCandidate {
			if err := c.readDelivery(ctx, input, &a); err != nil {
				return a, err
			}
		}
	} else if a.State != "ADMITTED" && a.State != "UNKNOWN" {
		return a, contracts.Reject(contracts.CodeMissingLineage, "confirmed state has no pinned child run")
	}
	return a, nil
}

func matchesAdmission(m contracts.Manifest, a contracts.Admission, digest string) bool {
	id := m.WorkflowID()
	if repair := a.DraftRepair; repair != nil {
		if !m.DeliverCandidate || repair.OriginalRun.WorkflowID != id || repair.OriginalRun.RunID == "" ||
			repair.OriginalRequestSHA256 != digest || repair.OriginalRun.RunID == a.Run.RunID {
			return false
		}
		id = repair.WorkflowID()
	}
	return a.SchemaVersion == contracts.Version && a.Scope == m.Scope && a.EpochID == m.EpochID && a.TaskID == m.TaskID &&
		a.SubmissionID == m.SubmissionID && a.RequestDigest == digest && a.Run.WorkflowID == id
}

func (c *Controller) readProcess(ctx context.Context, input contracts.FixtureInput, a *contracts.Admission) error {
	if a.Process != nil {
		return a.Process.Validate(input, a.Run)
	}
	if a.State == "UNKNOWN" {
		return nil
	}
	value, err := c.client.QueryWorkflow(ctx, a.Run.WorkflowID, a.Run.RunID, workflows.ProcessStatusQuery)
	if err != nil {
		return lineageError(err)
	}
	var process contracts.ProcessProgress
	if err := value.Get(&process); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "invalid worker progress readback", err)
	}
	if err := process.Validate(input, a.Run); err != nil {
		return err
	}
	a.Process = &process
	a.State = process.State
	if a.State == "SUCCEEDED" {
		// The admission must accept the artifact before reporting success.
		a.State = "RUNNING"
	}
	return nil
}

// SignalProcess targets only the verified child's first run. A signal confirms
// a durable request, while the returned status may still await worker proof.
func (c *Controller) SignalProcess(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, stop bool) (contracts.Admission, error) {
	return c.signalProcess(ctx, r, m, "", stop)
}

// VerifyOperatorReceipt checks existing admission lineage without bootstrapping it.
func (c *Controller) VerifyOperatorReceipt(ctx context.Context, r contracts.EnrollmentReceipt) error {
	if err := c.checkReceipt(r, false); err != nil {
		return err
	}
	_, err := c.verifyEnrollment(ctx, r)
	return err
}

// OperatorStatus follows the admitted manifest to the exact original or corrective child.
func (c *Controller) OperatorStatus(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID string) (contracts.Admission, error) {
	a, err := c.Status(ctx, r, m)
	if err != nil {
		return contracts.Admission{}, err
	}
	if runID != "" && a.Run.RunID == runID {
		return a, nil
	}
	if runID != "" && a.State == "SUCCEEDED" && a.Delivery != nil && a.Delivery.Call.Attempt == 1 {
		repair, err := c.draftRepairStatus(ctx, r, m, a.Run)
		if err == nil && repair.Run.RunID == runID {
			return repair, nil
		}
		var coded *contracts.Error
		if err != nil && (!errors.As(err, &coded) || coded.Code != contracts.CodeMissingLineage) {
			return contracts.Admission{}, err
		}
	}
	return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "operator targets a different child run")
}

func (c *Controller) draftRepairStatus(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, original contracts.RunRef) (contracts.Admission, error) {
	value, err := c.client.QueryWorkflow(ctx, r.WorkflowID, r.RunID, workflows.DraftRepairStatusQuery, m, original)
	if err != nil {
		return contracts.Admission{}, lineageError(err)
	}
	var result workflows.StatusResult
	if err := value.Get(&result); err != nil {
		return contracts.Admission{}, contracts.WithCause(contracts.CodeUnknown, "invalid draft repair status", err)
	}
	if result.Error != nil {
		return contracts.Admission{}, result.Error
	}
	if result.Admission.DraftRepair == nil || result.Admission.DraftRepair.OriginalRun != original {
		return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "draft repair status differs from its original run")
	}
	return c.readAdmission(ctx, r, m, result.Admission)
}

// SignalOperatorProcess accepts only a nonempty pinned child run.
func (c *Controller) SignalOperatorProcess(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID string, stop bool) (contracts.Admission, error) {
	if runID == "" {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "operator signal requires an exact child run")
	}
	return c.signalProcess(ctx, r, m, runID, stop)
}

func (c *Controller) signalProcess(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, expectedRun string, stop bool) (contracts.Admission, error) {
	if !m.ExecuteWorker {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "task has no admitted worker process")
	}
	status := c.Status
	if expectedRun != "" {
		status = func(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest) (contracts.Admission, error) {
			return c.OperatorStatus(ctx, r, m, expectedRun)
		}
	}
	a, err := status(ctx, r, m)
	if err != nil {
		return a, err
	}
	if a.State == "SUCCEEDED" || a.State == "FAILED" || a.State == "STOPPED" ||
		(a.Process != nil && a.Process.Receipt != nil && !a.Process.Receipt.LeaseOccupied) {
		return a, nil
	}
	if a.Run.RunID == "" {
		return a, contracts.Reject(contracts.CodeMissingLineage, "cannot signal a process without a pinned child run")
	}
	signal := workflows.ReconcileProcessSignal
	if stop {
		signal = workflows.CancelProcessSignal
	}
	if err := c.client.SignalWorkflow(ctx, a.Run.WorkflowID, a.Run.RunID, signal, a.RequestDigest); err != nil {
		return a, lineageError(err)
	}
	return status(ctx, r, m)
}

func (c *Controller) Evidence(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest) (contracts.EvidenceDocument, error) {
	a, err := c.Status(ctx, r, m)
	if err != nil {
		return contracts.EvidenceDocument{}, err
	}
	if a.State != "SUCCEEDED" {
		return contracts.EvidenceDocument{}, contracts.Reject(contracts.CodeEvidenceLost, "task has no successful evidence outcome yet")
	}
	return c.readEvidence(ctx, m, a)
}

func (c *Controller) readEvidence(ctx context.Context, m contracts.Manifest, a contracts.Admission) (contracts.EvidenceDocument, error) {
	store := evidence.Store{Root: c.enrollment.EvidenceRoot}
	doc, err := store.Read(ctx, a)
	if err != nil {
		return doc, err
	}
	if repair := a.DraftRepair; repair != nil {
		if err := store.VerifyDraftRepair(ctx, a, *repair); err != nil {
			return doc, err
		}
	}
	documentProcess, processErr := contracts.Digest(doc.Process)
	expectedProcess, _ := contracts.Digest(a.Process)
	documentDelivery, deliveryErr := contracts.Digest(doc.Delivery)
	expectedDelivery, _ := contracts.Digest(a.Delivery)
	if doc.BaseRevision != m.BaseRevision || doc.Message != m.Message || processErr != nil || documentProcess != expectedProcess ||
		deliveryErr != nil || documentDelivery != expectedDelivery {
		return doc, contracts.Reject(contracts.CodeConflict, "evidence contents differ from the admitted task")
	}
	if doc.Delivery != nil {
		for _, accepted := range doc.Delivery.Clarifications {
			if err := store.VerifyClarification(ctx, a, accepted); err != nil {
				return doc, err
			}
		}
	}
	return doc, nil
}
