//go:build integration

// Package integration exercises the public CLI against the pinned Temporal server.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	workflowservicepb "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const namespace = "default"

var quietLogger = log.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))

func TestFactoryRecovery(t *testing.T) {
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	binaryDir := t.TempDir()
	factory, factoryd := filepath.Join(binaryDir, "factory"), filepath.Join(binaryDir, "factoryd")
	command(t, repo, "go", "build", "-o", factory, "./cmd/factory")
	command(t, repo, "go", "build", "-o", factoryd, "./cmd/factoryd")
	version := strings.TrimSpace(string(command(t, repo, "temporal", "--version")))
	t.Logf("development server: %s", version)
	for _, mode := range []string{"shared", "separate"} {
		t.Run(mode, func(t *testing.T) { recovery(t, repo, factory, factoryd, mode) })
	}
}

func recovery(t *testing.T, repo, factory, factoryd, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(cancel)
	root := t.TempDir()
	ports := chooseTemporalFixturePorts(t)
	port := ports.grpc
	address := net.JoinHostPort("127.0.0.1", port)
	stateDir := filepath.Join(root, "temporal")
	startServer := func(forDeletion bool) *process {
		if !forDeletion {
			return startTemporal(t, ctx, repo, stateDir, ports)
		}
		// The normal launcher has already checked the CLI version and created
		// this private SQLite state. For fault injection only, flush transfer
		// queue acknowledgements every second, without jitter. Temporal still
		// requires the close task to be acknowledged before deleting history.
		return start(t, ctx, stateDir, "temporal", "--disable-config-env", "--disable-config-file", "server", "start-dev",
			"--ip", "127.0.0.1", "--port", port, "--http-port", ports.http, "--headless", "--db-filename", filepath.Join(stateDir, "temporal.sqlite"),
			"--dynamic-config-value", "history.transferProcessorEnsureCloseBeforeDelete=true",
			"--dynamic-config-value", `history.transferProcessorUpdateAckInterval="1s"`,
			"--dynamic-config-value", "history.transferProcessorUpdateAckIntervalJitterCoefficient=0")
	}
	server := startServer(false)
	c := dial(t, ctx, address)

	pair := decode[fixture.Pair](t, command(t, root, factory, "fixture", "--dir", filepath.Join(root, "targets"),
		"--object-format", "sha256", "--project-mode", mode, "--port", port))
	a, b := pair.Repositories[0], pair.Repositories[1]
	for _, target := range pair.Repositories {
		format := strings.TrimSpace(string(command(t, target.Repository, "git", "rev-parse", "--show-object-format")))
		if format != "sha256" {
			t.Fatalf("fixture repository uses %q, expected SHA-256", format)
		}
		command(t, root, factory, "validate", "--enrollment", target.Enrollment, "--manifest", target.Manifest)
	}

	observed, err := c.WorkflowService().DescribeNamespace(ctx, &workflowservicepb.DescribeNamespaceRequest{Namespace: namespace})
	if err != nil {
		t.Fatal(err)
	}
	retention := observed.GetConfig().GetWorkflowExecutionRetentionTtl().AsDuration()
	if retention != 24*time.Hour {
		t.Fatalf("cold server retention is %v, expected 24h", retention)
	}
	enroll := func(target fixture.Target, receipt string) contracts.EnrollmentReceipt {
		return decode[contracts.EnrollmentReceipt](t, command(t, root, factory, "enroll", "--enrollment", target.Enrollment, "--receipt", receipt))
	}
	reject(t, root, contracts.CodeInvalid, factory, "enroll", "--enrollment", a.Enrollment, "--receipt", a.Receipt)
	if _, err := os.Stat(a.Receipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected enrollment created a receipt or its absence could not be checked: %v", err)
	}
	command(t, root, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	controller := start(t, ctx, root, factoryd, "--enrollment", a.Enrollment)
	ra, rb := enroll(a, a.Receipt), enroll(b, b.Receipt)
	if ra.RunID == "" || rb.RunID == "" || ra.WorkflowID == rb.WorkflowID || enroll(a, a.Receipt) != ra {
		t.Fatal("enrollment or retry did not return its pinned, repository-scoped identity")
	}

	baseManifest := read[contracts.Manifest](t, a.Manifest)
	manifestB := read[contracts.Manifest](t, b.Manifest)
	if baseManifest.TaskID != manifestB.TaskID || baseManifest.SubmissionID != manifestB.SubmissionID ||
		baseManifest.BaseRevision != manifestB.BaseRevision || baseManifest.Scope.RepositoryID == manifestB.Scope.RepositoryID ||
		(baseManifest.Scope.ProjectID == manifestB.Scope.ProjectID) != (mode == "shared") {
		t.Fatal("fixture does not exercise identical local task IDs, submission IDs and revisions across requested scopes")
	}
	manifestArgs := func(subcommand string, target fixture.Target, manifest string) []string {
		return []string{subcommand, "--enrollment", target.Enrollment, "--receipt", target.Receipt, "--manifest", manifest}
	}
	status := func(target fixture.Target) contracts.Admission {
		return decode[contracts.Admission](t, command(t, root, factory, manifestArgs("status", target, target.Manifest)...))
	}

	// Both independent client processes submit the same authenticated fixture identity.
	type result struct {
		out []byte
		err error
	}
	submissions := make(chan result, 2)
	var submitted []contracts.RunRef
	for range cap(submissions) {
		go func() {
			out, err := invoke(ctx, root, factory, manifestArgs("submit", a, a.Manifest)...)
			submissions <- result{out, err}
		}()
	}
	for range cap(submissions) {
		reply := <-submissions
		if reply.err != nil {
			t.Fatalf("concurrent submit failed: %v: %s", reply.err, reply.out)
		}
		admitted := decode[contracts.Admission](t, reply.out)
		if admitted.Scope != baseManifest.Scope || admitted.Run.WorkflowID != baseManifest.WorkflowID() {
			t.Fatal("concurrent submit returned a different task identity")
		}
		submitted = append(submitted, admitted.Run)
	}
	active := status(a)
	if active.State != "RUNNING" || active.Run.RunID == "" {
		t.Fatalf("expected a pinned running task before kill: %q", active.State)
	}
	for _, ref := range submitted {
		if ref.RunID != "" && ref != active.Run {
			t.Fatal("concurrent submit returned a second child run")
		}
	}
	until(t, ctx, 5*time.Second, "child timer to start", func() bool {
		h := history(t, ctx, c, active.Run)
		return count(h, enumspb.EVENT_TYPE_TIMER_STARTED) == 1
	})
	controller.stop(t, syscall.SIGKILL)
	stopped := history(t, ctx, c, active.Run)
	if count(stopped, enumspb.EVENT_TYPE_TIMER_FIRED) != 0 || count(stopped, enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED) != 0 {
		t.Fatal("controller was killed after the timer fired; did not exercise mid-run recovery")
	}
	controller = start(t, ctx, root, factoryd, "--enrollment", a.Enrollment)
	after := status(a)
	if after.Run != active.Run {
		t.Fatal("controller restart changed the pinned child")
	}

	conflict := baseManifest
	conflict.Message = "different payload for the same submission"
	conflicting := filepath.Join(root, "conflicting.json")
	write(t, conflicting, conflict)
	reject(t, root, contracts.CodeConflict, factory, manifestArgs("submit", a, conflicting)...)
	reject(t, root, contracts.CodeConflict, factory, manifestArgs("submit", b, a.Manifest)...)
	second := decode[contracts.Admission](t, command(t, root, factory, manifestArgs("submit", b, b.Manifest)...))
	if second.Scope != manifestB.Scope || second.Run.WorkflowID == active.Run.WorkflowID {
		t.Fatal("colliding local task identity resolved outside its repository")
	}

	var finishedA, finishedB contracts.Admission
	until(t, ctx, 25*time.Second, "both results to finish", func() bool {
		finishedA, finishedB = status(a), status(b)
		if finishedA.State == "FAILED" || finishedB.State == "FAILED" {
			t.Fatalf("fake worker did not finish cleanly: %s, %s", finishedA.State, finishedB.State)
		}
		return finishedA.State == "SUCCEEDED" && finishedB.State == "SUCCEEDED"
	})
	if finishedA.Run != active.Run || finishedA.Artifact == nil || finishedB.Artifact == nil ||
		finishedA.Artifact.RelativePath == finishedB.Artifact.RelativePath {
		t.Fatal("terminal results lost the original child or collided across repositories")
	}
	original := decode[contracts.Admission](t, command(t, root, factory, manifestArgs("submit", a, a.Manifest)...))
	if original.Run != finishedA.Run || original.Artifact == nil || *original.Artifact != *finishedA.Artifact {
		t.Fatal("completed duplicate did not return the same child and artifact")
	}

	// A restore checkpoint can be verified before starting any effectful poller.
	checkpointA, checkpointB := filepath.Join(root, "checkpoint-a.json"), filepath.Join(root, "checkpoint-b.json")
	write(t, checkpointA, finishedA)
	write(t, checkpointB, finishedB)
	checkpointForeignResult := filepath.Join(root, "checkpoint-foreign-result.json")
	withDelivery := finishedA
	withDelivery.Delivery = &contracts.DeliveryProgress{}
	write(t, checkpointForeignResult, withDelivery)
	restoreArgs := func(target fixture.Target, checkpoint string) []string {
		return append(manifestArgs("restore-check", target, target.Manifest), "--checkpoint", checkpoint)
	}

	// Restart the controller and server with the same SQLite-backed state.
	restartServer := func(forDeletion bool) {
		controller.stop(t, syscall.SIGTERM)
		c.Close()
		server.stop(t, syscall.SIGTERM)
		server = startServer(forDeletion)
		c = dial(t, ctx, address)
		for _, item := range []struct {
			target     fixture.Target
			checkpoint string
			want       contracts.Admission
		}{{a, checkpointA, finishedA}, {b, checkpointB, finishedB}} {
			restored := decode[contracts.Admission](t, command(t, root, factory, restoreArgs(item.target, item.checkpoint)...))
			if restored.Run != item.want.Run || restored.Artifact == nil || *restored.Artifact != *item.want.Artifact {
				t.Fatal("restore check returned a different run or artifact")
			}
		}
		reject(t, root, contracts.CodeConflict, factory, restoreArgs(a, checkpointB)...)
		reject(t, root, contracts.CodeConflict, factory, restoreArgs(a, checkpointForeignResult)...)
		controller = start(t, ctx, root, factoryd, "--enrollment", a.Enrollment)
	}
	restartServer(false)
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	replayer.RegisterWorkflowWithOptions(workflows.Fixture, workflow.RegisterOptions{Name: workflows.FixtureWorkflow})
	for _, item := range []struct {
		target   fixture.Target
		receipt  contracts.EnrollmentReceipt
		finished contracts.Admission
	}{{a, ra, finishedA}, {b, rb, finishedB}} {
		admissionRef := contracts.RunRef{WorkflowID: item.receipt.WorkflowID, RunID: item.receipt.RunID}
		admissionHistory := history(t, ctx, c, admissionRef)
		childHistory := history(t, ctx, c, item.finished.Run)
		if count(admissionHistory, enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_STARTED) != 1 ||
			count(admissionHistory, enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED) != 1 ||
			count(childHistory, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED) != 1 ||
			count(childHistory, enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED) != 1 {
			t.Fatal("server history does not contain exactly one child execution and terminal success")
		}
		for _, events := range []*historypb.History{admissionHistory, childHistory} {
			if err := replayer.ReplayWorkflowHistory(quietLogger, events); err != nil {
				t.Fatal("replay of actual recorded history:", err)
			}
		}
		doc := decode[contracts.EvidenceDocument](t, command(t, root, factory, manifestArgs("evidence", item.target, item.target.Manifest)...))
		e := read[contracts.Enrollment](t, item.target.Enrollment)
		artifactPath := filepath.Join(e.EvidenceRoot, filepath.FromSlash(item.finished.Artifact.RelativePath))
		blob, err := os.ReadFile(artifactPath)
		if err != nil || doc.Run != item.finished.Run || doc.Scope != item.finished.Scope ||
			contracts.SHA256(blob) != item.finished.Artifact.SHA256 || int64(len(blob)) != item.finished.Artifact.Size {
			t.Fatalf("evidence after server restart did not match the recorded result: %v", err)
		}
		files, err := os.ReadDir(filepath.Dir(artifactPath))
		if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(artifactPath) {
			t.Fatalf("run did not produce exactly one artifact: %v", err)
		}
		t.Logf("repository=%s task=%s workflow=%s run=%s artifact_sha256=%s", doc.Scope.RepositoryID, doc.TaskID,
			doc.Run.WorkflowID, doc.Run.RunID, item.finished.Artifact.SHA256)
	}
	if finishedA.Artifact.RelativePath == finishedB.Artifact.RelativePath ||
		filepath.Base(finishedA.Artifact.RelativePath) != filepath.Base(finishedB.Artifact.RelativePath) {
		t.Fatal("colliding artifact filenames did not have distinct scoped storage")
	}
	reject(t, root, contracts.CodeConflict, factory, manifestArgs("evidence", a, b.Manifest)...)
	reject(t, root, contracts.CodeConflict, factory, manifestArgs("evidence", b, a.Manifest)...)

	if mode == "separate" {
		return // History deletion behavior does not vary with project grouping.
	}
	restartServer(true)
	removeHistory(t, ctx, c, finishedA.Run)
	reject(t, root, contracts.CodeMissingLineage, factory, restoreArgs(a, checkpointA)...)
	reject(t, root, contracts.CodeMissingLineage, factory, manifestArgs("submit", a, a.Manifest)...)
	if events := history(t, ctx, c, contracts.RunRef{WorkflowID: ra.WorkflowID, RunID: ra.RunID}); count(events, enumspb.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED) != 1 {
		t.Fatal("missing child history triggered a second dispatch")
	}
	removeHistory(t, ctx, c, contracts.RunRef{WorkflowID: ra.WorkflowID, RunID: ra.RunID})
	reject(t, root, contracts.CodeMissingLineage, factory, "enroll", "--enrollment", a.Enrollment,
		"--receipt", filepath.Join(root, "different-receipt.json"))
	if _, err := c.DescribeWorkflowExecution(ctx, ra.WorkflowID, ""); !isMissing(err) {
		t.Fatalf("missing admission history was recreated or lookup failed: %v", err)
	}
}

func command(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	out, err := invoke(ctx, dir, name, args...)
	if err != nil {
		t.Fatalf("%s failed: %v: %s", filepath.Base(name), err, out)
	}
	return out
}

func invoke(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stderr.Bytes(), err
	}
	return stdout.Bytes(), nil
}

func reject(t *testing.T, dir, code, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := invoke(ctx, dir, name, args...)
	if err == nil {
		t.Fatalf("expected %s, got success: %s", code, out)
	}
	// The Temporal SDK may log diagnostics to stderr before the CLI's JSON error.
	lines := bytes.Split(bytes.TrimSpace(out), []byte{'\n'})
	reply := decode[contracts.Error](t, lines[len(lines)-1])
	if reply.Code != code {
		t.Fatalf("expected %s, got %s (%s)", code, reply.Code, reply.Message)
	}
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode JSON: %v: %s", err, data)
	}
	return value
}

func read[T any](t *testing.T, path string) T {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return decode[T](t, data)
}

func write(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func until(t *testing.T, ctx context.Context, limit time.Duration, description string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s: %v", description, ctx.Err())
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", description)
		case <-tick.C:
		}
	}
}

// Keep explicitly assigned frontend ports below the normal Linux and macOS
// ephemeral ranges used by Temporal's other listeners and client sockets.
const (
	temporalPortMin   = 10000
	temporalPortCount = 10000
)

type temporalFixturePorts struct {
	grpc, http string
}

func chooseTemporalFixturePorts(t *testing.T) temporalFixturePorts {
	t.Helper()
	return probeTemporalFixturePorts(t, temporalPortMin+rand.IntN(temporalPortCount))
}

func reserveTemporalFixturePort(start int) (net.Listener, error) {
	for offset := range temporalPortCount {
		port := temporalPortMin + (start-temporalPortMin+offset)%temporalPortCount
		listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if !errors.Is(err, syscall.EADDRINUSE) {
			return listener, err
		}
	}
	return nil, errors.New("no free loopback port for the Temporal development fixture")
}

func probeTemporalFixturePorts(t *testing.T, start int) temporalFixturePorts {
	t.Helper()
	grpc, err := reserveTemporalFixturePort(start)
	if err != nil {
		t.Fatal(err)
	}
	defer grpc.Close()
	// Hold the first listener while choosing the second. Release both before
	// launching Temporal so its frontend can bind them.
	http, err := reserveTemporalFixturePort(start)
	if err != nil {
		t.Fatal(err)
	}
	defer http.Close()
	return temporalFixturePorts{
		grpc: strconv.Itoa(grpc.Addr().(*net.TCPAddr).Port),
		http: strconv.Itoa(http.Addr().(*net.TCPAddr).Port),
	}
}

func TestTemporalFixturePortsSkipOccupied(t *testing.T) {
	listener, err := reserveTemporalFixturePort(temporalPortMin + rand.IntN(temporalPortCount))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	occupied := listener.Addr().(*net.TCPAddr).Port
	ports := probeTemporalFixturePorts(t, occupied)
	if ports.grpc == strconv.Itoa(occupied) || ports.http == strconv.Itoa(occupied) || ports.grpc == ports.http {
		t.Fatalf("occupied port %d or a repeated port entered the fixture pair: %+v", occupied, ports)
	}
}

func startTemporal(t *testing.T, ctx context.Context, repo, stateDir string, ports temporalFixturePorts) *process {
	t.Helper()
	return start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), stateDir, ports.grpc, ports.http)
}

func dial(t *testing.T, ctx context.Context, address string) client.Client {
	t.Helper()
	var c client.Client
	until(t, ctx, 15*time.Second, "Temporal to accept connections", func() bool {
		rpc, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var err error
		c, err = client.DialContext(rpc, client.Options{HostPort: address, Namespace: namespace, Logger: quietLogger})
		return err == nil
	})
	t.Cleanup(c.Close)
	return c
}

type process struct {
	cmd  *exec.Cmd
	done chan error
}

func start(t *testing.T, ctx context.Context, dir, name string, args ...string) *process {
	t.Helper()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	logFile, err := os.CreateTemp(t.TempDir(), "process-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logFile.Close() })
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &process{cmd: cmd, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if p.done != nil {
			_ = cmd.Process.Kill()
			<-p.done
		}
		if t.Failed() {
			if _, err := logFile.Seek(0, io.SeekStart); err == nil {
				out, _ := io.ReadAll(io.LimitReader(logFile, 16*1024))
				t.Logf("%s process log: %s", filepath.Base(name), out)
			}
		}
	})
	return p
}

func (p *process) stop(t *testing.T, signal syscall.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.done:
		p.done = nil
		if signal == syscall.SIGKILL {
			status, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
			if err == nil || !ok || status.Signal() != syscall.SIGKILL {
				t.Fatalf("did not observe crash by SIGKILL, got %v", err)
			}
		} else if err != nil {
			t.Fatalf("graceful shutdown failed: %v", err)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("process did not stop after signal")
	}
}

func history(t *testing.T, ctx context.Context, c client.Client, ref contracts.RunRef) *historypb.History {
	t.Helper()
	it := c.GetWorkflowHistory(ctx, ref.WorkflowID, ref.RunID, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	h := &historypb.History{}
	for it.HasNext() {
		event, err := it.Next()
		if err != nil {
			t.Fatal(err)
		}
		h.Events = append(h.Events, event)
	}
	return h
}

func count(history *historypb.History, eventType enumspb.EventType) int {
	n := 0
	for _, event := range history.Events {
		if event.EventType == eventType {
			n++
		}
	}
	return n
}

func isMissing(err error) bool {
	var missing *serviceerror.NotFound
	return errors.As(err, &missing)
}

func removeHistory(t *testing.T, ctx context.Context, c client.Client, ref contracts.RunRef) {
	t.Helper()
	started := time.Now()
	execution := &commonpb.WorkflowExecution{WorkflowId: ref.WorkflowID, RunId: ref.RunID}
	_, err := c.WorkflowService().DeleteWorkflowExecution(ctx, &workflowservicepb.DeleteWorkflowExecutionRequest{
		Namespace: namespace, WorkflowExecution: execution,
	})
	if err != nil {
		t.Fatal(err)
	}
	// A successful DeleteWorkflowExecution response only schedules deletion.
	// Inject the fault by verifying the exact history is gone before submitting.
	until(t, ctx, 25*time.Second, "workflow history deletion", func() bool {
		_, err := c.WorkflowService().GetWorkflowExecutionHistory(ctx, &workflowservicepb.GetWorkflowExecutionHistoryRequest{
			Namespace: namespace, Execution: execution,
		})
		return isMissing(err)
	})
	t.Logf("verified exact history absent after %s", time.Since(started).Round(time.Millisecond))
}
