//go:build darwin || linux

package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func reviewSourceFixture(t *testing.T) (Request, contracts.OperatorReviewSource) {
	t.Helper()
	m := contracts.Manifest{SchemaVersion: contracts.Version,
		Scope:   contracts.Scope{ProjectID: "repo", RepositoryID: "one", SourceID: "native"},
		EpochID: "epoch", TaskID: "task", SubmissionID: "submit",
		DeliverCandidate: true, BaseRevision: strings.Repeat("a", 40)}
	source := contracts.OperatorReviewSource{
		SchemaVersion: contracts.Version, Scope: m.Scope,
		Run:    contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"},
		Before: strings.Repeat("<", contracts.MaxCandidateCheckSource),
		After:  strings.Repeat(`"`, contracts.MaxCandidateCheckSource),
		Review: contracts.DeliveryReviewInput{
			BaseRevision: m.BaseRevision, CandidateRevision: strings.Repeat("b", 40),
			Tree: strings.Repeat("c", 40), File: "candidate.py",
			ProposalSHA256: strings.Repeat("d", 64), VerificationSHA256: strings.Repeat("e", 64),
			ObservedSHA256: strings.Repeat("f", 64),
			Bundle:         contracts.Artifact{RelativePath: "scope/bundle", Size: 10, SHA256: strings.Repeat("1", 64)},
		},
	}
	source.BeforeSHA256 = contracts.SHA256([]byte(source.Before))
	source.Review.BlobSHA256 = contracts.SHA256([]byte(source.After))
	source.RequestSHA256, _ = contracts.Digest(m)
	source.EvidenceSHA256, _ = contracts.Digest(source.Review)
	req := Request{SchemaVersion: contracts.Version, Operation: ReviewSource, RunID: source.Run.RunID,
		Manifest: m, EvidenceSHA256: source.EvidenceSHA256}
	return req, source
}

func TestReviewSourceOwnerSocketAndBoundedView(t *testing.T) {
	req, source := reviewSourceFixture(t)
	path := filepath.Join(socketDir(t), "review.sock")
	server, err := BindWithViews(t.Context(), path, func(context.Context, uint32, Request) (contracts.Admission, error) {
		t.Error("review source reached a mutation handler")
		return contracts.Admission{}, nil
	}, ViewHandlers{ReviewSource: func(_ context.Context, request Request) (contracts.OperatorReviewSource, error) {
		if request.EvidenceSHA256 != source.EvidenceSHA256 || request.Manifest.Scope != source.Scope ||
			request.RunID != source.Run.RunID {
			return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeConflict, "different readback pin")
		}
		return source, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve() }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	got, err := CallReviewSource(t.Context(), path, req)
	if err != nil || got != source {
		t.Fatalf("source response did not preserve the two maximum-size files: %v", err)
	}
	foreign := req
	foreign.Manifest.Scope.RepositoryID = "peer"
	foreign.EvidenceSHA256 = strings.Repeat("0", 64)
	var coded *contracts.Error
	if _, err := CallReviewSource(t.Context(), path, foreign); !errors.As(err, &coded) || coded.Code != contracts.CodeConflict {
		t.Fatalf("foreign digest or scope was not rejected: %v", err)
	}

	rec := httptest.NewRecorder()
	writeValue(rec, http.StatusOK, response{SchemaVersion: contracts.Version, ReviewSource: &source})
	if rec.Code != http.StatusOK || rec.Body.Len() <= maxWire || rec.Body.Len() > maxReviewSourceWire ||
		bytes.Contains(rec.Body.Bytes(), []byte(`\u003c`)) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected capture envelope %d/%d", rec.Code, rec.Body.Len())
	}
	legacy := httptest.NewRecorder()
	writeResponse(legacy, http.StatusOK, &contracts.Admission{Reason: source.Before + source.After}, nil)
	if legacy.Code != http.StatusInternalServerError {
		t.Fatal("the previous response limit expanded")
	}
}

func TestReviewSourceRejectsForeignWireViews(t *testing.T) {
	req, source := reviewSourceFixture(t)
	h := handle(100, func(context.Context, uint32, Request) (contracts.Admission, error) {
		t.Error("review source entered a mutation handler")
		return contracts.Admission{}, nil
	}, ViewHandlers{ReviewSource: func(_ context.Context, _ Request) (contracts.OperatorReviewSource, error) {
		t.Error("request should have failed access or wire checks")
		return source, nil
	}})
	withOperation := func(operation string) Request {
		r := req
		r.Operation = operation
		return r
	}
	withoutEvidence := req
	withoutEvidence.EvidenceSHA256 = ""
	for _, tc := range []struct {
		owner uint32
		req   Request
		want  int
	}{
		{101, req, http.StatusForbidden},
		{100, withOperation(Status), http.StatusBadRequest},
		{100, withOperation(Export), http.StatusBadRequest},
		{100, withOperation(Cancel), http.StatusBadRequest},
		{100, withOperation(Reconcile), http.StatusBadRequest},
		{100, withoutEvidence, http.StatusBadRequest},
	} {
		body, err := json.Marshal(tc.req)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), peerKey{}, peer{uid: tc.owner, valid: true})
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, request)
		if rec.Code != tc.want || bytes.Contains(rec.Body.Bytes(), []byte(`"before"`)) {
			t.Fatalf("request %s got status %d, wanted %d", tc.req.Operation, rec.Code, tc.want)
		}
	}
}

func TestReviewSourceDoesNotReturnAnotherReview(t *testing.T) {
	req, source := reviewSourceFixture(t)
	req.EvidenceSHA256 = strings.Repeat("0", 64)
	h := handle(100, func(context.Context, uint32, Request) (contracts.Admission, error) {
		t.Fatal("review source reached a mutation handler")
		return contracts.Admission{}, nil
	}, ViewHandlers{ReviewSource: func(_ context.Context, _ Request) (contracts.OperatorReviewSource, error) {
		return source, nil
	}})
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), peerKey{}, peer{uid: 100, valid: true})
	probe := httptest.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	probe.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, probe)
	if rec.Code != http.StatusInternalServerError || bytes.Contains(rec.Body.Bytes(), []byte(`"before"`)) {
		t.Fatal("the socket returned a view for a different review digest")
	}
}
