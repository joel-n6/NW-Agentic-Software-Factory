package control

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestDeliverySignalFencesNativeStartWhilePlanIsMissing(t *testing.T) {
	e, m, candidateRoot := clampTestTask(t)
	journal, plans := clampPrivateRoot(t), clampPrivateRoot(t)
	id, err := worker.JournalID(journal)
	if err != nil {
		t.Fatal(err)
	}
	builder := clampNative{config: lima.WorkerConfig{StateRoot: journal}, plans: plans,
		target: contracts.WorkerTarget{JournalID: id}}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	in := contracts.FixtureInput{Enrollment: e, Manifest: m}
	in.RequestDigest, _ = contracts.Digest(m)
	var starts atomic.Int32
	active, stop := context.WithCancel(t.Context())
	defer stop()
	watched := clampBuilderFunc(func(ctx context.Context, call contracts.DeliveryCall, ref contracts.LaunchRef, action string) (ClampProposal, error) {
		if action == contracts.DeliveryStart {
			starts.Add(1)
			// Send the signal only after the real activity has prepared its candidate.
			// Enqueue it on the SDK event loop without blocking that loop.
			env.RegisterDelayedCallback(func() {
				err := env.SignalWorkflowByID(m.WorkflowID(), workflows.DeliveryControlSignal,
					contracts.DeliveryControl{RequestSHA256: in.RequestDigest, Action: contracts.DeliveryCancel})
				if err != nil {
					t.Error(err)
				}
			}, 0)
			ctx = active
		}
		return builder.Proposal(ctx, call, ref, action, "")
	})
	d := ClampDelivery{Enrollment: e, CandidateRoot: candidateRoot, Builder: watched}
	act := activities.Delivery{Runner: d, Scope: e.Scope, ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision}
	env.SetTestTimeout(20 * time.Second)
	env.SetStartTime(m.IssuedAt)
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: e.WorkflowID(), TaskQueue: e.TaskQueue})
	env.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
	env.RegisterActivityWithOptions(act.Advance, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	env.ExecuteWorkflow(func(ctx workflow.Context) (contracts.DeliveryResult, error) {
		parent := workflow.GetInfo(ctx).WorkflowExecution
		input := in
		input.Admission = &contracts.RunRef{WorkflowID: parent.ID, RunID: parent.RunID}
		ctx = workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowID: m.WorkflowID(), TaskQueue: e.TaskQueue})
		var out contracts.DeliveryResult
		err := workflow.ExecuteChildWorkflow(ctx, workflows.DeliveryWorkflow, input).Get(ctx, &out)
		return out, err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var out contracts.DeliveryResult
	if err := env.GetWorkflowResult(&out); err != nil {
		t.Fatal(err)
	}
	if n := starts.Load(); n != 1 {
		t.Fatalf("expected one actual build start, got %d", n)
	}
	p := out.Progress
	if p.State != "STOPPED" || !p.CancellationRequested || p.Receipt == nil || p.Receipt.Outcome != contracts.DeliveryStopped {
		t.Fatalf("cancel while waiting for a plan did not finish with stop proof: %+v", out)
	}
	ref := deliveryLaunch(p.Call, "builder")
	callSHA, _ := contracts.Digest(p.Call)
	wanted, _ := contracts.Digest(worker.NoDispatch{Ref: ref, CallSHA256: callSHA, JournalID: id})
	if p.Receipt.EvidenceSHA256 != wanted {
		t.Fatalf("workflow stop was not bound to the worker fence: %+v", p.Receipt)
	}
	replayed, err := builder.Proposal(t.Context(), p.Call, ref, contracts.DeliveryCancel, "")
	if err != nil || replayed.NoDispatch == nil {
		t.Fatalf("owner restart could not read the no-dispatch fence: %+v %v", replayed, err)
	}
}

func TestClampRepairRejectsIdenticalBlobBeforeWritingAnotherCommit(t *testing.T) {
	e, m, root := clampTestTask(t)
	digest, _ := contracts.Digest(m)
	call := contracts.DeliveryCall{Scope: e.Scope, Run: contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "child-run"},
		RequestSHA256: digest, ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision,
		Stage: contracts.DeliveryBuild, Attempt: 1, IssuedAt: m.IssuedAt, Deadline: e.ExpiresAt}
	ref := deliveryLaunch(call, "builder")
	prepared, err := candidate.Prepare(t.Context(), root, e, ref)
	if err != nil {
		t.Fatal(err)
	}
	source := []byte("def clamp_percent(value):\n    return min(99, max(value, 0))\n")
	fromWorker := candidate.ProposalArtifact{Launch: ref, Text: source, SHA256: contracts.SHA256(source), Source: candidate.WorkerProposal}
	prior, err := candidate.ApplyProposal(t.Context(), root, e, ref, candidate.ProposalScope{
		SchemaVersion: contracts.Version, Launch: ref, EnrollmentSHA256: prepared.Binding.EnrollmentSHA256,
		BaseRevision: e.BaseRevision, WorkspaceSHA256: prepared.WorkspaceSHA256, BaseTree: prepared.Tree,
		File: contracts.CheckFixturePath, PreimageSHA256: contracts.SHA256([]byte(clampBase)),
	}, fromWorker)
	if err != nil {
		t.Fatal(err)
	}
	call.Attempt, call.Candidate, call.Predecessor = 2, prior.CandidateRevision, contracts.SHA256([]byte("failed check"))
	call.Decision = &contracts.DeliveryDecision{ID: "repair-first", Action: contracts.DeliveryRepair, Run: call.Run,
		RequestSHA256: digest, Candidate: call.Candidate, EvidenceSHA256: call.Predecessor}
	next := deliveryLaunch(call, "builder")
	fromWorker.Launch = next
	d := ClampDelivery{Enrollment: e, CandidateRoot: root, Builder: clampTestBuilder{fromWorker}}
	step := contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart}
	got, err := d.Advance(t.Context(), step)
	if err != nil || call.CheckResult(got) != nil || got.Outcome != contracts.DeliveryRejected {
		t.Fatalf("identical blob was accepted as a repair: %+v %v", got, err)
	}
	other := []byte("def clamp_percent(value):\n    return min(100, max(value, 0))\n")
	fromWorker.Text, fromWorker.SHA256 = other, contracts.SHA256(other)
	d.Builder = clampTestBuilder{fromWorker}
	got, err = d.Advance(t.Context(), step)
	if err != nil || call.CheckResult(got) != nil || got.Outcome != contracts.DeliveryAccepted {
		t.Fatalf("a content-changing repair was refused: %+v %v", got, err)
	}
}

type clampBuilderFunc func(context.Context, contracts.DeliveryCall, contracts.LaunchRef, string) (ClampProposal, error)

func (f clampBuilderFunc) Proposal(ctx context.Context, call contracts.DeliveryCall, ref contracts.LaunchRef, action, _ string) (ClampProposal, error) {
	return f(ctx, call, ref, action)
}

type clampTestBuilder struct{ artifact candidate.ProposalArtifact }

func (b clampTestBuilder) Proposal(context.Context, contracts.DeliveryCall, contracts.LaunchRef, string, string) (ClampProposal, error) {
	return ClampProposal{Artifact: &b.artifact}, nil
}

func clampTestTask(t *testing.T) (contracts.Enrollment, contracts.Manifest, string) {
	t.Helper()
	pair := testRepositories(t)
	target := pair.Repositories[0]
	read := func(path string, out any) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
	var e contracts.Enrollment
	var m contracts.Manifest
	read(target.Enrollment, &e)
	read(target.Manifest, &m)
	if err := os.WriteFile(filepath.Join(e.RepositoryPath, contracts.CheckFixturePath), []byte(clampBase), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", e.RepositoryPath, "-c", "user.name=Factory Test", "-c", "user.email=test@example.invalid"}, args...)...)
		for _, item := range os.Environ() {
			if !strings.HasPrefix(item, "GIT_") {
				cmd.Env = append(cmd.Env, item)
			}
		}
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture git: %s: %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("add", "--", contracts.CheckFixturePath)
	git("commit", "--no-gpg-sign", "-m", "Add clamp fixture")
	e.BaseRevision = git("rev-parse", "HEAD")
	e.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("clamp config"))}
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	now := time.Now().UTC()
	e.IssuedAt, e.ExpiresAt = now.Add(-time.Minute), now.Add(time.Minute)
	m.BaseRevision, m.DeliverCandidate, m.DelaySeconds, m.IssuedAt = e.BaseRevision, true, 0, now
	return e, m, clampPrivateRoot(t)
}

func clampPrivateRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestExpiredNativeBuildFencesWithoutLatePlan(t *testing.T) {
	e, m, root := clampTestTask(t)
	journal := clampPrivateRoot(t)
	id, err := worker.JournalID(journal)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := contracts.Digest(m)
	call := contracts.DeliveryCall{Scope: e.Scope, Run: contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "expired-child"},
		RequestSHA256: digest, ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision,
		Stage: contracts.DeliveryBuild, Attempt: 1, IssuedAt: m.IssuedAt.Add(-time.Second), Deadline: m.IssuedAt}
	d := ClampDelivery{Enrollment: e, CandidateRoot: root, Builder: clampNative{
		config: lima.WorkerConfig{StateRoot: journal}, plans: clampPrivateRoot(t), target: contracts.WorkerTarget{JournalID: id},
	}}
	for _, action := range []string{contracts.DeliveryStart, contracts.DeliveryObserve} {
		result, err := d.Advance(t.Context(), contracts.DeliveryStep{Call: call, Action: action})
		if err != nil || call.CheckResult(result) != nil || result.Outcome != contracts.DeliveryRejected {
			t.Fatalf("expired no-plan builder did not produce a terminal fenced outcome: %+v %v", result, err)
		}
	}
}
