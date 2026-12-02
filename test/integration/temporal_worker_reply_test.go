//go:build integration

package integration

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowservicepb "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

type processReply struct {
	call    contracts.ProcessCall
	receipt contracts.LaunchReceipt
	token   []byte
	attempt int32
	err     error
}

// TestTemporalLostWorkerCompletion uses a real Temporal Activity timeout and
// real worker receipts. The fault only withholds delivery of the first reply.
func TestTemporalLostWorkerCompletion(t *testing.T) {
	limaHome, limaBinary := os.Getenv("FACTORY_TEST_LIMA_HOME"), os.Getenv("FACTORY_TEST_LIMA_PATH")
	if limaHome == "" && limaBinary == "" {
		t.Skip("set FACTORY_TEST_LIMA_HOME and FACTORY_TEST_LIMA_PATH for the disposable guest acceptance check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root := t.TempDir()
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	factory := filepath.Join(root, "factory")
	command(t, repo, "go", "build", "-o", factory, "./cmd/factory")
	port := freePort(t)
	address := net.JoinHostPort("127.0.0.1", port)
	start(t, ctx, repo, filepath.Join(repo, "scripts", "start-temporal.sh"), filepath.Join(root, "temporal"), port)
	c := dial(t, ctx, address)
	command(t, root, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	pair := decode[fixture.Pair](t, command(t, root, factory, "fixture", "--dir", filepath.Join(root, "targets"),
		"--object-format", "sha256", "--project-mode", "shared", "--port", port))
	a, b := pair.Repositories[0], pair.Repositories[1]
	enrollment := read[contracts.Enrollment](t, a.Enrollment)
	peerEnrollment := read[contracts.Enrollment](t, b.Enrollment)
	if enrollment.Scope == peerEnrollment.Scope || enrollment.Scope.ProjectID != peerEnrollment.Scope.ProjectID {
		t.Fatal("fixture must have distinct repositories sharing one project")
	}
	journal := filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := lima.WorkerConfig{SchemaVersion: contracts.Version, StateRoot: journal, LimaPath: limaBinary,
		LimaHome: limaHome, Instance: "factory-f03"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	runner := cfg.Runner()
	identity, err := runner.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	limits := worker.CapacityLimits{SchemaVersion: contracts.Version, Host: 1,
		Projects: []worker.ProjectCapacity{{ProjectID: enrollment.Scope.ProjectID, Limit: 1}}}
	pin, err := limits.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.EnrollCapacity(ctx, journal, limits); err != nil {
		t.Fatal(err)
	}
	id, err := worker.JournalID(journal)
	if err != nil {
		t.Fatal(err)
	}
	target := contracts.WorkerTarget{RunnerID: identity.RunnerID, BootID: identity.BootID, JournalID: id, CapacitySHA256: pin}
	enrollment.Worker = &target
	enrollment.TaskQueue = contracts.ExpectedWorkerTaskQueue(enrollment.EvidenceRoot, enrollment.Scope, target)
	write(t, a.Enrollment, enrollment)
	manifest := read[contracts.Manifest](t, a.Manifest)
	manifest.ExecuteWorker, manifest.DelaySeconds = true, 8
	write(t, a.Manifest, manifest)
	svc := worker.Service{Root: journal, Runner: runner, CapacitySHA256: pin}
	p := activities.ProcessFixture{Worker: svc, Target: &target, Scope: enrollment.Scope, TaskQueue: enrollment.TaskQueue,
		JournalID: func() (string, error) { return worker.JournalID(journal) }}
	running, held, retried := make(chan processReply, 1), make(chan processReply, 1), make(chan processReply, 1)
	allowRetry := make(chan struct{})
	startActivity := func(activityCtx context.Context, input contracts.ProcessCall) (contracts.LaunchReceipt, error) {
		info := activity.GetInfo(activityCtx)
		receipt, err := p.Start(activityCtx, input)
		reply := processReply{call: input, receipt: receipt, token: info.TaskToken, attempt: info.Attempt, err: err}
		if info.Attempt != 1 {
			retried <- reply
			select {
			case <-allowRetry:
			case <-activityCtx.Done():
				return receipt, activityCtx.Err()
			}
			return receipt, err
		}
		running <- reply
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for reply.err == nil && reply.receipt.LeaseOccupied {
			select {
			case <-activityCtx.Done():
				return reply.receipt, activityCtx.Err()
			case <-ticker.C:
				reply.receipt, reply.err = p.Observe(activityCtx, input)
			}
		}
		held <- reply
		return reply.receipt, activity.ErrResultPending
	}
	poller := temporalworker.New(c, enrollment.TaskQueue, temporalworker.Options{WorkerStopTimeout: 3 * time.Second})
	poller.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	poller.RegisterWorkflowWithOptions(workflows.ProcessFixture, workflow.RegisterOptions{Name: workflows.ProcessFixtureWorkflow})
	poller.RegisterActivityWithOptions(startActivity, activity.RegisterOptions{Name: workflows.StartProcessActivity})
	poller.RegisterActivityWithOptions(p.Observe, activity.RegisterOptions{Name: workflows.ObserveProcessActivity})
	poller.RegisterActivityWithOptions(p.Stop, activity.RegisterOptions{Name: workflows.StopProcessActivity})
	store := activities.Activities{Store: evidence.Store{Root: enrollment.EvidenceRoot}, EvidenceRoot: enrollment.EvidenceRoot}
	poller.RegisterActivityWithOptions(store.WriteEvidence, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	if err := poller.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(poller.Stop)
	command(t, root, factory, "enroll", "--enrollment", a.Enrollment, "--receipt", a.Receipt)
	invoke := func(operation string) contracts.Admission {
		return decode[contracts.Admission](t, command(t, root, factory, operation, "--enrollment", a.Enrollment,
			"--receipt", a.Receipt, "--manifest", a.Manifest))
	}
	initial := invoke("submit")
	next := func(ch <-chan processReply, what string) processReply {
		t.Helper()
		select {
		case reply := <-ch:
			if reply.err != nil {
				t.Fatalf("%s: %v", what, reply.err)
			}
			return reply
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
			return processReply{}
		}
	}
	first := next(running, "original worker start")
	if first.receipt.State != contracts.LaunchRunning || first.attempt != 1 || first.call.Request.Ref.Run != initial.Run {
		t.Fatalf("original real worker did not start: %+v", first.receipt)
	}
	cleanup := func(ref contracts.LaunchRef) {
		t.Cleanup(func() {
			stop, end := context.WithTimeout(context.Background(), 15*time.Second)
			defer end()
			if result, err := svc.Stop(stop, ref); err != nil || result.LeaseOccupied {
				t.Errorf("fixture cleanup did not confirm stop: %v", err)
			}
		})
	}
	cleanup(first.call.Request.Ref)
	peer := first.call.Request
	peer.Ref.Scope = peerEnrollment.Scope
	if _, err := svc.Start(ctx, peer); err == nil {
		t.Fatal("peer reserved the only slot before the original stop proof")
	} else {
		var coded *contracts.Error
		if !errors.As(err, &coded) || coded.Code != contracts.CodeCapacity {
			t.Fatalf("expected exact capacity refusal, got %v", err)
		}
	}
	if _, err := svc.Observe(ctx, peer.Ref); err == nil {
		t.Fatal("capacity denial left a peer reservation")
	} else {
		var coded *contracts.Error
		if !errors.As(err, &coded) || coded.Code != contracts.CodeMissingLineage {
			t.Fatalf("capacity denial left unverifiable peer lineage: %v", err)
		}
	}
	lost := next(held, "withheld terminal worker receipt")
	observation := lost.receipt.Observation
	if lost.receipt.State != contracts.LaunchExited || lost.receipt.LeaseOccupied || observation == nil ||
		observation.ExitCode == nil || *observation.ExitCode != 0 || !observation.StopProof.Complete() ||
		observation.InvocationID != first.receipt.Observation.InvocationID {
		t.Fatalf("fixture did not persist its original successful stop: %+v", lost.receipt)
	}
	invoke("cancel")
	second := next(retried, "actual Temporal Activity timeout and retry")
	if second.attempt != 2 || second.call != first.call || !reflect.DeepEqual(second.receipt, lost.receipt) {
		t.Fatalf("Activity retry changed the launch or durable receipt: attempt=%d receipt=%+v", second.attempt, second.receipt)
	}
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(lost.receipt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.WorkflowService().RespondActivityTaskCompleted(ctx, &workflowservicepb.RespondActivityTaskCompletedRequest{
		Namespace: namespace, TaskToken: lost.token, Result: payloads, Identity: "factory-f08-late-reply-fixture",
	})
	var expired *serviceerror.NotFound
	if !errors.As(err, &expired) {
		t.Fatalf("server did not refuse the obsolete completion token: %v", err)
	}
	close(allowRetry)
	var final contracts.Admission
	until(t, ctx, 10*time.Second, "cancellation with the original stop receipt", func() bool {
		final = invoke("status")
		return final.Process != nil && final.Process.State == "STOPPED"
	})
	if final.Run != initial.Run || final.Process.Call != first.call || !reflect.DeepEqual(final.Process.Receipt, &lost.receipt) ||
		!final.Process.CancellationRequested || final.Artifact != nil {
		t.Fatalf("late success replaced cancellation: %+v", final)
	}
	events := history(t, ctx, c, initial.Run)
	if count(events, enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED) != 1 || count(events, enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED) != 1 ||
		count(events, enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED) != 1 {
		t.Fatal("Temporal history contains an extra activity or accepted completion")
	}
	for _, event := range events.Events {
		if started := event.GetActivityTaskStartedEventAttributes(); started != nil &&
			(started.Attempt != 2 || started.GetLastFailure().GetTimeoutFailureInfo().GetTimeoutType() != enumspb.TIMEOUT_TYPE_START_TO_CLOSE) {
			t.Fatalf("second real Activity did not follow a server start-to-close timeout: %v", started)
		}
	}
	peerReceipt, err := svc.Start(ctx, peer)
	if err != nil || peerReceipt.State != contracts.LaunchRunning || peerReceipt.UnitName == lost.receipt.UnitName {
		t.Fatalf("peer could not start after exact stop proof: %+v %v", peerReceipt, err)
	}
	cleanup(peer.Ref)
	t.Logf("Temporal attempt %d recovered the same Lima invocation; expired success refused, canceled task produced no artifact, peer slot reused", second.attempt)
}
