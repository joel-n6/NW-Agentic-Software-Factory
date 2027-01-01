//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	workflowservicepb "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// The server and both workflows are real. The worker supplies synthetic
// candidate receipts and writes the completed document to the real store.
func TestServiceHandoff(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) { testServiceHandoffFormat(t, format) })
	}
}

func testServiceHandoffFormat(t *testing.T, format string) {
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	root := t.TempDir()
	ports := chooseTemporalFixturePorts(t)
	startTemporal(t, ctx, repo, filepath.Join(root, "temporal"), ports)
	c := dial(t, ctx, net.JoinHostPort("127.0.0.1", ports.grpc))
	namespaceInfo, err := c.WorkflowService().DescribeNamespace(ctx, &workflowservicepb.DescribeNamespaceRequest{Namespace: namespace})
	if err != nil || namespaceInfo.GetNamespaceInfo().GetId() == "" {
		t.Fatalf("read disposable namespace: %v", err)
	}
	port, err := strconv.Atoi(ports.grpc)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := fixture.Create(ctx, fixture.Options{Directory: filepath.Join(root, "fixtures"), ObjectFormat: format, ProjectMode: "shared", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range pair.Repositories {
		got := strings.TrimSpace(string(command(t, target.Repository, "git", "rev-parse", "--show-object-format")))
		if got != format {
			t.Fatalf("fixture Git format = %q, want %q", got, format)
		}
	}
	for i, name := range []string{"service", "owner", "cancel", "denied", "lost-write-reply"} {
		t.Run(name, func(t *testing.T) {
			testServiceHandoffRound(t, ctx, c, namespaceInfo.GetNamespaceInfo().GetId(), pair.Repositories[i%len(pair.Repositories)], name)
		})
	}
}

func testServiceHandoffRound(t *testing.T, ctx context.Context, clientConn client.Client, namespaceID string, target fixture.Target, scenario string) {
	serviceWins := scenario != "owner"
	t.Helper()
	pin := func(s string) string { return contracts.SHA256([]byte(s)) }
	digest := func(v any) string {
		t.Helper()
		got, err := contracts.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	e := read[contracts.Enrollment](t, target.Enrollment)
	m := read[contracts.Manifest](t, target.Manifest)
	m.DeliverCandidate, m.DelaySeconds = true, 0
	e.EpochID, m.EpochID = scenario, scenario
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Delivery = &contracts.DeliveryTarget{ConfigSHA256: pin("synthetic configuration"), File: task.File, TaskSHA256: digest(task),
		RepairGrant: contracts.DraftRepairGrant{
			Version: 1, Attempts: 2, ManifestSHA256: digest(m), Issue: 66,
			Repository:     contracts.PublicGitHubRepository{Owner: "fixture", Name: "service-handoff", ID: 197},
			CriteriaSHA256: pin("approved criteria"), SettingsRevision: pin("reviewed settings"),
			CorrectionSHA256: pin("approved correction"), Check: contracts.ReviewCheck{Name: "check", AppID: 15368},
			LocalHandoff: contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalOnly},
			Service:      contracts.LocalReviewAuthority{Principal: "review-service", PublicKey: base64.StdEncoding.EncodeToString(pub)},
		}}
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	installation := pin("test installation")
	queue := e.PollQueue(installation)
	store := evidence.Store{Root: e.EvidenceRoot}
	// Use fixture Git IDs for the synthetic revisions and trees. Evidence
	// digests remain SHA-256 regardless of the repository object format.
	objectID := func(label string) string {
		t.Helper()
		file := filepath.Join(t.TempDir(), "object")
		if err := os.WriteFile(file, []byte(label), 0600); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(command(t, target.Repository, "git", "hash-object", "--no-filters", "--", file)))
	}
	candidate := objectID("synthetic candidate")
	bundle := contracts.Artifact{RelativePath: "snapshot/candidate.bundle", Size: 16, SHA256: pin("synthetic bundle")}
	check := pin("passing isolated check")
	review := contracts.DeliveryReviewInput{BaseRevision: e.BaseRevision, CandidateRevision: candidate,
		Tree: objectID("synthetic tree"), File: task.File, BlobSHA256: pin("synthetic blob"), ProposalSHA256: pin("synthetic proposal"),
		VerificationSHA256: check, ObservedSHA256: pin("observed verification"), Bundle: bundle}
	reviewDigest := digest(review)

	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	handoffStarted := make(chan contracts.DeliveryCall, 1)
	var handoffs atomic.Int32
	poller := worker.New(clientConn, queue, worker.Options{WorkerStopTimeout: 2 * time.Second})
	poller.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	poller.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
	runner := handoffRunner(func(callCtx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		call := step.Call
		if err := call.Validate(); err != nil {
			return contracts.DeliveryStageResult{}, err
		}
		callDigest, err := contracts.Digest(call)
		if err != nil {
			return contracts.DeliveryStageResult{}, err
		}
		result := contracts.DeliveryStageResult{CallSHA256: callDigest, Outcome: contracts.DeliveryAccepted, EvidenceSHA256: callDigest, Candidate: call.Candidate}
		if step.Action == contracts.DeliveryCheckPlan {
			result.EvidenceSHA256 = pin("exact synthetic plan")
			return result, nil
		}
		switch call.Stage {
		case contracts.DeliveryCommit:
			result.Candidate = candidate
		case contracts.DeliveryVerify:
			result.EvidenceSHA256 = check
		case contracts.DeliveryReview, contracts.DeliveryHandoff:
			result.Review, result.EvidenceSHA256 = &review, reviewDigest
			if call.Stage == contracts.DeliveryHandoff {
				if handoffs.Add(1) != 1 {
					return contracts.DeliveryStageResult{}, errors.New("duplicate handoff activity")
				}
				handoffStarted <- call
				select {
				case <-release:
					if scenario == "cancel" {
						return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError("readback interrupted", contracts.CodeConflict, nil)
					}
				case <-callCtx.Done():
					return contracts.DeliveryStageResult{}, callCtx.Err()
				}
				result.Artifact = &bundle
			}
		}
		return result, nil
	})
	guard := &fixtureHandoff{scenario: scenario, store: store, enrollment: e, manifest: m, installation: installation}
	route := activities.Delivery{Runner: runner, Scope: e.Scope, BaseRevision: e.BaseRevision,
		ConfigSHA256: e.Delivery.ConfigSHA256, File: e.Delivery.File, TaskSHA256: e.Delivery.TaskSHA256, Handoff: guard}
	poller.RegisterActivityWithOptions(route.Advance, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	writer := activities.Activities{Store: store, EvidenceRoot: e.EvidenceRoot, Handoff: guard}
	poller.RegisterActivityWithOptions(writer.WriteEvidence, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	if err := poller.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(poller.Stop)

	parentInput := workflows.EnrollmentInput{Enrollment: e, NamespaceID: namespaceID, InstallationID: installation}
	parent, err := clientConn.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: e.WorkflowID(), TaskQueue: queue}, workflows.AdmissionWorkflow, parentInput)
	if err != nil {
		t.Fatal(err)
	}
	parentRef := contracts.RunRef{WorkflowID: parent.GetID(), RunID: parent.GetRunID()}
	parentStart := history(t, ctx, clientConn, parentRef).GetEvents()[0].GetWorkflowExecutionStartedEventAttributes()
	var retainedParent workflows.EnrollmentInput
	if err := converter.GetDefaultDataConverter().FromPayloads(parentStart.GetInput(), &retainedParent); err != nil || digest(retainedParent) != digest(parentInput) {
		t.Fatalf("unexpected parent input: %v", err)
	}
	submitted, err := clientConn.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
		WorkflowID: parentRef.WorkflowID, RunID: parentRef.RunID, UpdateID: "admit-service-handoff-fixture",
		UpdateName: workflows.SubmitUpdate, Args: []any{m}, WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	var a contracts.Admission
	if err != nil {
		t.Fatal(err)
	}
	if err := submitted.Get(ctx, &a); err != nil || a.Run.WorkflowID != m.WorkflowID() || a.Run.RunID == "" {
		t.Fatalf("missing delivery child: %v", err)
	}
	child := a.Run
	childStart := history(t, ctx, clientConn, child).GetEvents()[0].GetWorkflowExecutionStartedEventAttributes()
	var in contracts.FixtureInput
	wantInput := contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: digest(m), Admission: &parentRef, InstallationID: installation}
	childParent := childStart.GetParentWorkflowExecution()
	if err := converter.GetDefaultDataConverter().FromPayloads(childStart.GetInput(), &in); err != nil ||
		digest(in) != digest(wantInput) || childParent.GetWorkflowId() != parentRef.WorkflowID || childParent.GetRunId() != parentRef.RunID {
		t.Fatalf("delivery history is outside its enrolled parent: %v", err)
	}
	var pending contracts.DeliveryProgress
	until(t, ctx, 6*time.Second, "delivery pending handoff decision", func() bool {
		value, err := clientConn.QueryWorkflow(ctx, child.WorkflowID, child.RunID, workflows.DeliveryStatusQuery)
		return err == nil && value.Get(&pending) == nil && pending.State == "WAITING_DECISION" && pending.Receipt != nil
	})
	value, err := clientConn.QueryWorkflow(ctx, child.WorkflowID, child.RunID, workflows.DeliveryDecisionDeadlineQuery,
		pending.Receipt.CallSHA256, pending.Receipt.EvidenceSHA256)
	var deadline time.Time
	if err != nil {
		t.Fatal(err)
	}
	if err := value.Get(&deadline); err != nil || deadline.IsZero() {
		t.Fatalf("pending decision deadline unavailable: %v", err)
	}
	sign := func(at, expires time.Time) contracts.LocalHandoffDecision {
		t.Helper()
		statement, err := contracts.PrepareLocalHandoff(in, pending, expires.UTC(), at)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(statement)
		if err != nil {
			t.Fatal(err)
		}
		return contracts.LocalHandoffDecision{Statement: statement, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))}
	}
	at := time.Now().UTC()
	signed := sign(at, deadline)
	if err := store.RecordServiceHandoff(ctx, in, pending, signed, deadline.UTC(), at); err != nil {
		t.Fatal(err)
	}
	if recovered, err := store.ResumeServiceHandoff(ctx, in, pending, deadline.UTC(), at); err != nil || recovered != signed {
		t.Fatalf("retained decision could not be recovered before submission: %v", err)
	}
	findings := "Owner accepted the synthetic handoff."
	owner := contracts.DeliveryDecision{ID: "approve-fixture", Action: contracts.DeliveryApprove, Run: child,
		RequestSHA256: in.RequestDigest, Candidate: pending.Call.Candidate, EvidenceSHA256: pending.Receipt.EvidenceSHA256, FindingsSHA256: pin(findings)}
	submit := func(id, name string, input any, stage client.WorkflowUpdateStage) (client.WorkflowUpdateHandle, error) {
		return clientConn.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{WorkflowID: child.WorkflowID, RunID: child.RunID,
			UpdateID: id, UpdateName: name, Args: []any{input}, WaitForStage: stage})
	}
	update := func(id, name string, input, result any) error {
		handle, err := submit(id, name, input, client.WorkflowUpdateStageCompleted)
		if err != nil {
			return err
		}
		return handle.Get(ctx, result)
	}
	expectConflict := func(err error) {
		t.Helper()
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || app.Type() != contracts.CodeConflict {
			t.Fatalf("expected a decision conflict on the active child, got %v", err)
		}
	}
	var serviceReply contracts.LocalHandoffDecision
	var ownerReply contracts.DeliveryDecision
	// Neither an invalid signature nor a valid one for a different
	// deadline can consume the pending owner's decision.
	invalid := signed
	invalid.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	expectConflict(update("invalid-signature", workflows.DeliveryServiceHandoffUpdate, invalid, &serviceReply))
	shortened := sign(at, deadline.Add(-time.Second))
	expectConflict(update("wrong-window", workflows.DeliveryServiceHandoffUpdate, shortened, &serviceReply))
	const serviceUpdateID = "approve-service-handoff"
	if serviceWins {
		// Discard the initial handle without reading the completed reply.
		if _, err := submit(serviceUpdateID, workflows.DeliveryServiceHandoffUpdate, signed, client.WorkflowUpdateStageAccepted); err != nil {
			t.Fatalf("service approval was not admitted: %v", err)
		}
	} else {
		if err := store.RecordReview(ctx, a, 42, contracts.OperatorReview{Decision: owner, Findings: findings}); err != nil {
			t.Fatal(err)
		}
		if err := update("approve-owner-handoff", workflows.DeliveryDecisionUpdate, owner, &ownerReply); err != nil || ownerReply != owner {
			t.Fatalf("owner approval was not recorded: %v", err)
		}
	}
	select {
	case call := <-handoffStarted:
		if serviceWins && (call.Decision != nil || call.ServiceHandoff == nil || *call.ServiceHandoff != signed) ||
			!serviceWins && (call.ServiceHandoff != nil || call.Decision == nil || *call.Decision != owner) {
			t.Fatal("handoff activity saw different approval authority")
		}
	case <-ctx.Done():
		t.Fatalf("handoff activity did not start: %v", ctx.Err())
	}
	value, err = clientConn.QueryWorkflow(ctx, child.WorkflowID, child.RunID, workflows.DeliveryDecisionDeadlineQuery,
		pending.Receipt.CallSHA256, pending.Receipt.EvidenceSHA256)
	var after time.Time
	if err != nil || value.Get(&after) != nil || !after.IsZero() {
		t.Fatalf("decision window still available after approval: %v", err)
	}
	if serviceWins {
		expectConflict(update("late-owner-handoff", workflows.DeliveryDecisionUpdate, owner, &ownerReply))
		handle := clientConn.GetWorkflowUpdateHandle(client.GetWorkflowUpdateHandleOptions{WorkflowID: child.WorkflowID, RunID: child.RunID, UpdateID: serviceUpdateID})
		if err := handle.Get(ctx, &serviceReply); err != nil || serviceReply != signed {
			t.Fatalf("lost service approval reply could not be recovered: %v", err)
		}
		serviceReply = contracts.LocalHandoffDecision{}
		if err := update("retry-service-handoff", workflows.DeliveryServiceHandoffUpdate, signed, &serviceReply); err != nil || serviceReply != signed {
			t.Fatalf("identical approval with a fresh update ID did not return the accepted decision: %v", err)
		}
		otherAt := time.Now().UTC()
		conflict := sign(otherAt, deadline)
		if conflict == signed {
			t.Fatal("conflicting approval did not differ")
		}
		expectConflict(update("conflicting-service-handoff", workflows.DeliveryServiceHandoffUpdate, conflict, &serviceReply))
	} else {
		expectConflict(update("late-service-handoff", workflows.DeliveryServiceHandoffUpdate, signed, &serviceReply))
	}
	signal := func(action string) {
		t.Helper()
		err := clientConn.SignalWorkflow(ctx, child.WorkflowID, child.RunID, workflows.DeliveryControlSignal,
			contracts.DeliveryControl{Action: action, RequestSHA256: in.RequestDigest})
		if err != nil {
			t.Fatal(err)
		}
	}
	awaitState := func(state string) {
		t.Helper()
		until(t, ctx, 6*time.Second, state, func() bool {
			value, err := clientConn.QueryWorkflow(ctx, child.WorkflowID, child.RunID, workflows.DeliveryStatusQuery)
			var p contracts.DeliveryProgress
			return err == nil && value.Get(&p) == nil && p.State == state
		})
	}
	wantState := "SUCCEEDED"
	if scenario == "cancel" {
		signal(contracts.DeliveryCancel)
		awaitState("CANCEL_REQUESTED")
		wantState = "STOPPED"
	}
	if scenario == "denied" {
		wantState = "FAILED"
	}
	unblock()
	if scenario == "lost-write-reply" {
		awaitState("UNKNOWN")
		signal(contracts.DeliveryReconcile)
	}
	var finished contracts.DeliveryResult
	if err := clientConn.GetWorkflow(ctx, child.WorkflowID, child.RunID).Get(ctx, &finished); err != nil || finished.Progress.State != wantState {
		t.Fatalf("approved child failed to complete: %v (%s)", err, finished.Progress.State)
	}
	var status workflows.StatusResult
	until(t, ctx, 4*time.Second, "parent's completed handoff record", func() bool {
		value, err := clientConn.QueryWorkflow(ctx, parentRef.WorkflowID, parentRef.RunID, workflows.StatusQuery, m)
		return err == nil && value.Get(&status) == nil && status.Error == nil && status.Admission.State == wantState
	})
	a = status.Admission
	if a.Run != child || digest(a.Delivery) != digest(&finished.Progress) || handoffs.Load() != 1 {
		t.Fatal("parent did not retain the sole handoff outcome")
	}
	verifyDeliveryReplay(t, history(t, ctx, clientConn, child))
	if wantState != "SUCCEEDED" {
		var wantWrites int32
		if scenario == "denied" {
			wantWrites = 1
		}
		if a.Artifact != nil || finished.Evidence != nil || guard.writes.Load() != wantWrites || guard.dispatches.Load() != 1 {
			t.Fatal("blocked handoff attempted another activity or returned evidence")
		}
		return
	}
	if a.Artifact == nil || finished.Evidence == nil || *a.Artifact != *finished.Evidence {
		t.Fatal("parent did not retain the approved handoff evidence")
	}
	doc, err := store.Read(ctx, a)
	if err != nil || digest(doc.Delivery) != digest(a.Delivery) {
		t.Fatalf("retained document differs from the authenticated completion: %v", err)
	}
	if err := store.VerifyFinalHandoff(ctx, in, a); err != nil {
		t.Fatalf("retained handoff did not verify with its original authority: %v", err)
	}
	var wantCalls int32
	if serviceWins {
		wantCalls = 1
	}
	wantWrites := wantCalls
	if scenario == "lost-write-reply" {
		wantWrites++
	}
	if guard.dispatches.Load() != wantCalls || guard.writes.Load() != wantWrites {
		t.Fatal("activity routes did not match the accepted decision")
	}
}

// This fixture exercises both activity routes with synthetic candidate
// evidence. The installed worker's real settings and Git checks are separate.
type handoffRunner func(context.Context, contracts.DeliveryStep) (contracts.DeliveryStageResult, error)

func (r handoffRunner) Advance(ctx context.Context, s contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	return r(ctx, s)
}

type fixtureHandoff struct {
	scenario           string
	store              evidence.Store
	enrollment         contracts.Enrollment
	manifest           contracts.Manifest
	installation       string
	dispatches, writes atomic.Int32
}

func (g *fixtureHandoff) verify(ctx context.Context, c contracts.DeliveryCall) error {
	info := activity.GetInfo(ctx)
	if info.WorkflowExecution.ID != c.Run.WorkflowID || info.WorkflowExecution.RunID != c.Run.RunID ||
		info.Namespace != g.enrollment.Namespace || info.TaskQueue != g.enrollment.PollQueue(g.installation) ||
		info.WorkflowType == nil || info.WorkflowType.Name != workflows.DeliveryWorkflow {
		return errors.New("unexpected activity identity")
	}
	in := contracts.FixtureInput{Enrollment: g.enrollment, Manifest: g.manifest, RequestDigest: c.RequestSHA256,
		InstallationID: g.installation, Admission: &c.ServiceHandoff.Statement.Admission}
	return g.store.VerifyServiceHandoff(ctx, in, *c.ServiceHandoff)
}

func (g *fixtureHandoff) CheckHandoff(ctx context.Context, s contracts.DeliveryStep) error {
	g.dispatches.Add(1)
	return g.verify(ctx, s.Call)
}

func (g *fixtureHandoff) WriteHandoff(ctx context.Context, doc contracts.EvidenceDocument) (contracts.Artifact, error) {
	g.writes.Add(1)
	if err := g.verify(ctx, doc.Delivery.Call); err != nil {
		return contracts.Artifact{}, err
	}
	switch g.scenario {
	case "denied":
		return contracts.Artifact{}, contracts.Reject(contracts.CodeHandoffDenied, "fixture policy changed")
	case "lost-write-reply":
		if g.writes.Load() == 1 {
			if _, err := g.store.Write(ctx, doc); err != nil {
				return contracts.Artifact{}, err
			}
			return contracts.Artifact{}, contracts.Reject(contracts.CodeConflict, "fixture lost response")
		}
		recovered, ok, err := g.store.RecoverHandoff(ctx, doc)
		if err != nil || !ok {
			return contracts.Artifact{}, errors.New("missing evidence after lost reply")
		}
		return recovered, nil
	default:
		return g.store.Write(ctx, doc)
	}
}
