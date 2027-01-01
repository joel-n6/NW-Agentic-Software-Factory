package control

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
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

func TestDraftRepairBuildUsesTheSealedDraftAsItsParent(t *testing.T) {
	for _, tc := range []struct{ name, rejection string }{
		{"fresh correction", ""},
		{"repeat draft", "unchanged_repair"},
		{"restore enrolled file", "repair_removed_enrolled_change"},
	} {
		t.Run(tc.name, func(t *testing.T) { exerciseDraftRepairBuild(t, tc.rejection) })
	}
}

func exerciseDraftRepairBuild(t *testing.T, rejection string) {
	e, m, root := clampTestTask(t)
	ctx := t.Context()
	digest, _ := contracts.Digest(m)
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: contracts.CheckFixturePath,
		Instructions: "Clamp the percentage.", PreimageSHA256: contracts.SHA256([]byte(clampBase)), CheckSHA256: digest}
	taskSHA, _ := contracts.Digest(task)
	e.Delivery.File, e.Delivery.TaskSHA256 = task.File, taskSHA
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	original := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "original-run"}
	ref := deliveryLaunch(contracts.DeliveryCall{Scope: e.Scope, Run: original, TaskSHA256: taskSHA, Attempt: 1}, "builder")
	start, err := candidate.Prepare(ctx, root, e, ref)
	if err != nil {
		t.Fatal(err)
	}
	priorBytes := []byte("def clamp_percent(value):\n    return min(99, max(value, 0))\n")
	priorSHA := contracts.SHA256(priorBytes)
	prior, err := candidate.ApplyProposal(ctx, root, e, ref, candidate.ProposalScope{
		SchemaVersion: contracts.Version, Launch: ref, EnrollmentSHA256: start.Binding.EnrollmentSHA256,
		BaseRevision: e.BaseRevision, WorkspaceSHA256: start.WorkspaceSHA256, BaseTree: start.Tree,
		File: task.File, PreimageSHA256: task.PreimageSHA256,
	}, candidate.ProposalArtifact{Launch: ref, Text: priorBytes, SHA256: priorSHA, Source: candidate.WorkerProposal})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := candidate.Snapshot(ctx, root, e, ref, prior.CandidateRevision)
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.Rel(root, filepath.Join(bundle.Directory, "candidate.bundle"))
	if err != nil {
		t.Fatal(err)
	}
	view := contracts.DeliveryReviewInput{BaseRevision: e.BaseRevision, CandidateRevision: prior.CandidateRevision, Tree: prior.Tree,
		File: task.File, BlobSHA256: priorSHA, ProposalSHA256: prior.ScopeSHA256, VerificationSHA256: digest, ObservedSHA256: digest,
		Bundle: contracts.Artifact{RelativePath: path, Size: bundle.Manifest.BundleBytes, SHA256: bundle.Manifest.BundleSHA256}}
	reviewSHA, _ := contracts.Digest(view)
	now := time.Now().UTC()
	repair := contracts.DraftRepair{
		SchemaVersion: contracts.Version, OriginalRun: original, OriginalRequestSHA256: digest, HandoffEvidenceSHA256: digest,
		OriginalReview: view, Correction: "Allow a percentage of 100.", OwnerUID: uint32(os.Geteuid()), AuthorizedAt: now, Deadline: now.Add(time.Minute),
		Feedback: contracts.DraftRepairFeedback{RepositoryID: "11", PullRequestID: "22", PullRequestNumber: "1", EvidenceID: "33",
			Kind: contracts.DraftRepairCheckFailure, HeadRevision: prior.CandidateRevision, BaseRevision: e.BaseRevision,
			EvidenceSHA256: digest, PublicationSHA256: digest},
	}
	call := contracts.DeliveryCall{Scope: e.Scope, Run: contracts.RunRef{WorkflowID: repair.WorkflowID(), RunID: "repair-run"},
		RequestSHA256: digest, ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision, File: task.File, TaskSHA256: taskSHA,
		Stage: contracts.DeliveryBuild, Attempt: 2, IssuedAt: now, Deadline: now.Add(time.Minute), Candidate: prior.CandidateRevision,
		Predecessor: reviewSHA, RepairReason: contracts.RepairDraftFeedback, DraftRepair: &repair}
	d := ClampDelivery{Enrollment: e, CandidateRoot: root, Task: &task}
	requireRefusal := func() {
		t.Helper()
		var rejected *contracts.Error
		if _, err := d.repairInput(ctx, call); !errors.As(err, &rejected) || rejected.Code != contracts.CodeEvidenceLost {
			t.Fatalf("plan accepted an unverified owner correction: %v", err)
		}
		if _, err := d.Advance(ctx, contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart}); !errors.As(err, &rejected) || rejected.Code != contracts.CodeEvidenceLost {
			t.Fatalf("builder accepted an unverified owner correction: %v", err)
		}
	}
	requireRefusal()
	originalHandoff := contracts.DeliveryCall{Scope: e.Scope, Run: original, RequestSHA256: digest,
		ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision, File: task.File, TaskSHA256: taskSHA,
		Stage: contracts.DeliveryHandoff, Attempt: 1, IssuedAt: now, Deadline: now.Add(time.Minute), Candidate: prior.CandidateRevision,
		Predecessor: reviewSHA, Decision: &contracts.DeliveryDecision{ID: "approve-draft-original", Action: contracts.DeliveryApprove,
			Run: original, RequestSHA256: digest, Candidate: prior.CandidateRevision, EvidenceSHA256: reviewSHA, FindingsSHA256: digest}}
	stage := stageResult(originalHandoff, contracts.DeliveryAccepted, prior.CandidateRevision, view)
	stage.Review, stage.Artifact = &view, &view.Bundle
	_, err = (evidence.Store{Root: e.EvidenceRoot}).RecordDraftRepair(ctx,
		contracts.Admission{Scope: e.Scope, EpochID: e.EpochID, Run: original, RequestDigest: digest,
			State: "SUCCEEDED", Artifact: &contracts.Artifact{SHA256: digest},
			Delivery: &contracts.DeliveryProgress{Call: originalHandoff, State: "SUCCEEDED", Receipt: &stage}},
		uint32(os.Geteuid()), repair)
	if err != nil {
		t.Fatal(err)
	}
	records, err := filepath.Glob(filepath.Join(e.EvidenceRoot, "*", "draft-repair-*", "evidence.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("expected one retained owner correction, found %v: %v", records, err)
	}
	retained, err := os.ReadFile(records[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(records[0], []byte(strings.Replace(string(retained), repair.Correction, "Altered correction.", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	requireRefusal()
	if err := os.WriteFile(records[0], retained, 0o600); err != nil {
		t.Fatal(err)
	}
	modelInput, err := d.repairInput(ctx, call)
	if err != nil || modelInput.Correction != repair.Correction || modelInput.Prior != string(priorBytes) ||
		modelInput.CandidateRevision != prior.CandidateRevision || modelInput.EvidenceSHA256 != reviewSHA {
		t.Fatalf("builder inputs differ from the approved draft repair: %+v, %v", modelInput, err)
	}
	next := deliveryLaunch(call, "builder")
	bytes := []byte("def clamp_percent(value):\n    return min(100, max(value, 0))\n")
	switch rejection {
	case "unchanged_repair":
		bytes = priorBytes
	case "repair_removed_enrolled_change":
		bytes = []byte(clampBase)
	}
	d.Builder = clampTestBuilder{candidate.ProposalArtifact{Launch: next, Text: bytes,
		SHA256: contracts.SHA256(bytes), Source: candidate.WorkerProposal}}
	built, err := d.Advance(ctx, contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart})
	if rejection != "" {
		want := stageResult(call, contracts.DeliveryRejected, "", struct {
			Reason               string                  `json:"reason"`
			PreviousOutputSHA256 string                  `json:"previous_output_sha256"`
			Launch               contracts.LaunchReceipt `json:"launch"`
		}{rejection, priorSHA, contracts.LaunchReceipt{}})
		if err != nil || call.CheckResult(built) != nil || built.Outcome != contracts.DeliveryRejected ||
			built.Candidate != "" || built.EvidenceSHA256 != want.EvidenceSHA256 {
			t.Fatalf("expected %s bound to the sealed draft, got %+v, %v", rejection, built, err)
		}
		if _, err := candidate.ReadAppliedProposal(ctx, root, e, next); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected absent successor proposal, got %v", err)
		}
		if stored, err := candidate.ReadAppliedProposal(ctx, root, e, ref); err != nil || stored.CandidateRevision != prior.CandidateRevision || stored.OutputSHA256 != priorSHA {
			t.Fatalf("original draft changed after rejection: %+v, %v", stored, err)
		}
		return
	}
	if err != nil || built.Outcome != contracts.DeliveryAccepted || call.CheckResult(built) != nil {
		t.Fatalf("approved draft repair did not produce a bound build: %+v, %v", built, err)
	}
	call.Stage, call.Candidate, call.Predecessor, call.RepairReason = contracts.DeliveryCommit, "", built.EvidenceSHA256, ""
	committed, err := d.Advance(ctx, contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart})
	if err != nil || committed.Outcome != contracts.DeliveryAccepted || call.CheckResult(committed) != nil {
		t.Fatalf("approved draft repair did not produce a bound commit: %+v, %v", committed, err)
	}
	saved, err := candidate.ReadAppliedProposal(ctx, root, e, next)
	if err != nil || saved.Scope.BaseRevision != e.BaseRevision || saved.Scope.ParentRevision != prior.CandidateRevision ||
		saved.Scope.PreimageSHA256 != priorSHA || saved.CandidateRevision != committed.Candidate {
		t.Fatalf("repair did not bind both the enrolled base and original draft: %+v, %v", saved, err)
	}
	if err := os.Rename(records[0], records[0]+".missing"); err != nil {
		t.Fatal(err)
	}
	call.Candidate, call.Predecessor = committed.Candidate, digest
	for _, stage := range []string{contracts.DeliveryReview, contracts.DeliveryHandoff} {
		call.Stage = stage
		if stage == contracts.DeliveryHandoff {
			call.Decision = &contracts.DeliveryDecision{ID: "approve-repaired-draft", Action: contracts.DeliveryApprove,
				Run: call.Run, RequestSHA256: digest, Candidate: committed.Candidate, EvidenceSHA256: digest, FindingsSHA256: digest}
		}
		if err := call.Validate(); err != nil {
			t.Fatalf("test must reach the retained decision boundary: %v", err)
		}
		var rejected *contracts.Error
		if _, err := d.Advance(ctx, contracts.DeliveryStep{Call: call, Action: contracts.DeliveryStart}); !errors.As(err, &rejected) || rejected.Code != contracts.CodeEvidenceLost {
			t.Fatalf("%s treated the committed candidate as authorized after the owner decision was lost: %v", stage, err)
		}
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
	return clampTestTaskAt(t, contracts.CheckFixturePath)
}

func clampTestTaskAt(t *testing.T, file string) (contracts.Enrollment, contracts.Manifest, string) {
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
	path := filepath.Join(e.RepositoryPath, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(clampBase), 0o600); err != nil {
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
	git("add", "--", file)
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
