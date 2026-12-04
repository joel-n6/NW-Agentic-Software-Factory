package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

func TestDeliveryReadbackKeepsVerifiedRepairExpiryWithoutAChildQuery(t *testing.T) {
	c := Controller{}
	input := contracts.FixtureInput{DraftRepair: &contracts.DraftRepair{}}
	a := contracts.Admission{State: "FAILED", Reason: workflows.DraftRepairExpiredReason}
	if err := c.readDelivery(t.Context(), input, &a); err != nil || a.State != "FAILED" || a.Delivery != nil || a.Artifact != nil {
		t.Fatalf("terminal repair expiry changed on readback: %+v, %v", a, err)
	}
}

func TestDecisionUpdateConfirmsCloseAfterEarlierStatus(t *testing.T) {
	c, manifest := testController(t)
	manifest.DeliverCandidate = true
	manifest.SourceURI = "https://github.com/fixture/example/issues/7"
	request, err := contracts.Digest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	digest := contracts.SHA256([]byte("exact fixture evidence"))
	c.enrollment.Delivery = &contracts.DeliveryTarget{ConfigSHA256: digest}
	r := contracts.EnrollmentReceipt{WorkflowID: c.enrollment.WorkflowID(), RunID: "parent"}
	a := contracts.Admission{Run: contracts.RunRef{WorkflowID: manifest.WorkflowID(), RunID: "child"},
		RequestDigest: request, State: "WAITING_DECISION"}
	bundle := contracts.Artifact{RelativePath: "fixture/candidate.bundle", SHA256: digest, Size: 7}
	view := contracts.DeliveryReviewInput{BaseRevision: manifest.BaseRevision, CandidateRevision: "candidate", Tree: "tree",
		File: contracts.CheckFixturePath, BlobSHA256: digest, ProposalSHA256: digest, VerificationSHA256: digest,
		ObservedSHA256: digest, Bundle: bundle}
	viewDigest, _ := contracts.Digest(view)
	call := contracts.DeliveryCall{Scope: manifest.Scope, Run: a.Run, RequestSHA256: request, ConfigSHA256: digest,
		BaseRevision: manifest.BaseRevision, Stage: contracts.DeliveryHandoff, Attempt: 1, Candidate: view.CandidateRevision,
		IssuedAt: manifest.IssuedAt, Deadline: manifest.IssuedAt.Add(5 * time.Second), Predecessor: viewDigest,
		Decision: &contracts.DeliveryDecision{ID: "approval", Action: contracts.DeliveryApprove, Run: a.Run,
			RequestSHA256: request, Candidate: view.CandidateRevision, EvidenceSHA256: viewDigest, FindingsSHA256: digest}}
	callDigest, _ := contracts.Digest(call)
	closed := contracts.DeliveryResult{Progress: contracts.DeliveryProgress{State: "SUCCEEDED", Call: call,
		Receipt: &contracts.DeliveryStageResult{CallSHA256: callDigest, Outcome: contracts.DeliveryAccepted, Candidate: view.CandidateRevision,
			EvidenceSHA256: viewDigest, Review: &view, Artifact: &bundle}},
		Evidence: &contracts.Artifact{RelativePath: "fixture/evidence.json", SHA256: digest, Size: 9}}
	result, err := converter.GetDefaultDataConverter().ToPayloads(closed)
	if err != nil {
		t.Fatal(err)
	}
	childEvent := &historypb.HistoryEvent{Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{
		WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{Result: result}}}
	parentEvent := &historypb.HistoryEvent{Attributes: &historypb.HistoryEvent_ChildWorkflowExecutionCompletedEventAttributes{
		ChildWorkflowExecutionCompletedEventAttributes: &historypb.ChildWorkflowExecutionCompletedEventAttributes{
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: a.Run.WorkflowID, RunId: a.Run.RunID}, Result: result}}}
	notFound := serviceerror.NewNotFound("update not found")
	unavailable := serviceerror.NewUnavailable("history unavailable")
	for _, tc := range []struct {
		name, code string
		updateErr  error
		childErr   error
		parentErr  error
		noParent   bool
		reads      int
	}{
		{name: "closed after status", code: contracts.CodeConflict, updateErr: notFound, reads: 2},
		{name: "missing child", code: contracts.CodeMissingLineage, updateErr: notFound, childErr: serviceerror.NewNotFound("child deleted"), reads: 1},
		{name: "unavailable child", code: contracts.CodeUnknown, updateErr: notFound, childErr: unavailable, reads: 1},
		{name: "unavailable parent", code: contracts.CodeUnknown, updateErr: notFound, parentErr: unavailable, reads: 2},
		{name: "canceled confirmation", code: contracts.CodeUnknown, updateErr: notFound, childErr: context.Canceled, reads: 1},
		{name: "parent still recording", code: contracts.CodeUnknown, updateErr: notFound, noParent: true, reads: 2},
		{name: "uncertain decision update", code: contracts.CodeUnknown, updateErr: unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			c.client = decisionHistoryClient{read: func(workflowID, runID string, filter enums.HistoryEventFilterType) client.HistoryEventIterator {
				reads++
				switch filter {
				case enums.HISTORY_EVENT_FILTER_TYPE_CLOSE_EVENT:
					if workflowID != a.Run.WorkflowID || runID != a.Run.RunID {
						t.Fatalf("read wrong child execution: %s %s", workflowID, runID)
					}
					return &decisionHistoryIterator{eventIterator: eventIterator{event: childEvent}, err: tc.childErr}
				case enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT:
					if workflowID != r.WorkflowID || runID != r.RunID {
						t.Fatalf("read wrong parent execution: %s %s", workflowID, runID)
					}
					if tc.noParent {
						return &eventIterator{}
					}
					return &decisionHistoryIterator{eventIterator: eventIterator{event: parentEvent}, err: tc.parentErr}
				default:
					t.Fatalf("unexpected history filter: %s", filter)
					return nil
				}
			}}
			err := c.classifyDeliveryUpdateError(t.Context(), r, manifest, a, tc.updateErr)
			expectCode(t, err, tc.code)
			if reads != tc.reads || errors.Is(err, contracts.ErrDeliveryHandoffComplete) != (tc.code == contracts.CodeConflict) {
				t.Fatalf("unexpected confirmation: reads=%d error=%v", reads, err)
			}
		})
	}
}

type decisionHistoryClient struct {
	client.Client
	read func(workflowID, runID string, filter enums.HistoryEventFilterType) client.HistoryEventIterator
}

func (c decisionHistoryClient) GetWorkflowHistory(_ context.Context, workflowID, runID string, _ bool,
	filter enums.HistoryEventFilterType) client.HistoryEventIterator {
	return c.read(workflowID, runID, filter)
}

type decisionHistoryIterator struct {
	eventIterator
	err error
}

func (i *decisionHistoryIterator) Next() (*historypb.HistoryEvent, error) {
	if i.err != nil {
		return nil, i.err
	}
	return i.eventIterator.Next()
}
