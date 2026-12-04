//go:build darwin || linux

package operator

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestOwnerSocketReturnsExactDraftRepairChild(t *testing.T) {
	m := contracts.Manifest{Message: strings.Repeat("<", contracts.MaxMessage), DeliverCandidate: true, Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}}
	original := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"}
	successor := contracts.RunRef{WorkflowID: contracts.DraftRepairWorkflowID(original), RunID: "01234567-0123-4123-8234-0123456789ac"}
	bodySHA256 := contracts.SHA256([]byte("Inspect the rounding boundary."))
	request := contracts.OperatorDraftRepair{Proposal: contracts.DraftRepairProposal{
		SchemaVersion: contracts.Version, HandoffEvidenceSHA256: strings.Repeat("a", 64), PullRequestID: 48, PullRequestNumber: 3,
		FeedbackKind: contracts.DraftRepairChangesRequested, FeedbackID: 66, ReviewBodySHA256: bodySHA256, Correction: strings.Repeat("<", contracts.MaxMessage)},
		PublicationIntent:   []byte("{" + strings.Repeat(" ", contracts.MaxJSONDocumentBytes-2) + "}"),
		PublicationApproval: []byte("{\n" + strings.Repeat(" ", contracts.MaxJSONDocumentBytes-3) + "}")}
	intentSHA256 := contracts.SHA256(request.PublicationIntent)
	request.PublicationSHA256 = contracts.SHA256(request.PublicationApproval)
	retryAt := time.Date(2026, time.December, 3, 22, 45, 0, 0, time.UTC)
	a := func() contracts.Admission {
		digest, _ := contracts.Digest(m)
		return contracts.Admission{SchemaVersion: contracts.Version, Scope: m.Scope, Run: successor, RequestDigest: digest,
			DraftRepair: &contracts.DraftRepair{OriginalRun: original, HandoffEvidenceSHA256: request.Proposal.HandoffEvidenceSHA256,
				Correction: request.Proposal.Correction, OwnerUID: uint32(os.Geteuid()), Feedback: contracts.DraftRepairFeedback{
					PullRequestID: "48", PullRequestNumber: "3", Kind: contracts.DraftRepairChangesRequested, EvidenceID: "66",
					PublicationSHA256: request.PublicationSHA256, ReviewBodySHA256: bodySHA256}}}
	}
	socket := filepath.Join(socketDir(t), "operator.sock")
	server, err := Bind(t.Context(), socket, func(_ context.Context, uid uint32, got Request) (contracts.Admission, error) {
		if uid != uint32(os.Geteuid()) {
			t.Error("unexpected socket owner")
		}
		if got.Operation == RepairDraft && (contracts.SHA256(got.DraftRepair.PublicationIntent) != intentSHA256 ||
			contracts.SHA256(got.DraftRepair.PublicationApproval) != request.PublicationSHA256) {
			t.Error("original publication bytes changed in transit")
		}
		out := a()
		if got.Operation == RepairDraft && got.DraftRepair.Proposal.FeedbackID == 67 {
			out.DraftRepair.Feedback.EvidenceID = "68"
		}
		if got.Operation == RepairDraft && got.DraftRepair.Proposal.FeedbackID == 69 {
			limit := &contracts.DraftRepairReadLimitError{RetryAt: retryAt}
			return contracts.Admission{}, contracts.WithCause(contracts.CodeUnknown, "private callback response", limit)
		}
		return out, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve() }()
	defer func() { _ = server.Close(); <-finished }()
	r := Request{SchemaVersion: contracts.Version, Operation: RepairDraft, RunID: original.RunID, Manifest: m, DraftRepair: &request}
	body, err := encodeWire(r)
	if err != nil || len(body) <= maxWire || len(body) >= maxRepairRequestWire {
		t.Fatalf("fixture must exceed the common request cap and fit the repair cap: %d, %v", len(body), err)
	}
	if got, err := Call(t.Context(), socket, r); err != nil || got.Run != successor {
		t.Fatalf("repair child: %+v, %v", got, err)
	}
	oversized := request
	oversized.PublicationIntent = append(bytes.Clone(request.PublicationIntent), '\n')
	if err := oversized.Validate(); err == nil {
		t.Fatal("oversized original publication file was accepted")
	}
	request.Proposal.FeedbackID = 67
	if _, err := Call(t.Context(), socket, r); err == nil {
		t.Fatal("accepted different owner feedback in the reply")
	}
	request.Proposal.FeedbackID = 69
	if _, err := Call(t.Context(), socket, r); err == nil || !strings.Contains(err.Error(), retryAt.Format(time.RFC3339)) ||
		strings.Contains(err.Error(), "private callback response") {
		t.Fatalf("quota retry time was lost or private detail was exposed: %v", err)
	}
	request.Proposal.FeedbackID = 66
	request.Proposal.ReviewBodySHA256 = contracts.SHA256([]byte("Inspect a different boundary."))
	if _, err := Call(t.Context(), socket, r); err == nil {
		t.Fatal("accepted a different version of the owner's review in the reply")
	}
	r.Operation, r.RunID, r.DraftRepair = Status, successor.RunID, nil
	if got, err := Call(t.Context(), socket, r); err != nil || got.Run != successor {
		t.Fatalf("repair status: %+v, %v", got, err)
	}
	r.RunID = original.RunID
	if _, err := Call(t.Context(), socket, r); err == nil {
		t.Fatal("returned successor status for the original child")
	}
}

func TestLargeOperatorRequestsOnlyReachDraftRepairEndpoint(t *testing.T) {
	operation := func(context.Context, uint32, Request) (contracts.Admission, error) {
		t.Error("oversized or misrouted request reached the operation")
		return contracts.Admission{}, nil
	}
	owner := uint32(os.Geteuid())
	handler := handle(owner, operation, ViewHandlers{})
	status, _ := encodeWire(Request{SchemaVersion: contracts.Version, RunID: "run", Operation: Status})
	for _, route := range []string{endpoint, listEndpoint, repairEndpoint} {
		body := status
		if route != repairEndpoint {
			body = append(body, bytes.Repeat([]byte(" "), maxWire)...)
		}
		ctx := context.WithValue(t.Context(), peerKey{}, peer{uid: owner, valid: true})
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, route, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		if out.Code != http.StatusBadRequest {
			t.Errorf("route %s returned %d", route, out.Code)
		}
	}
}
