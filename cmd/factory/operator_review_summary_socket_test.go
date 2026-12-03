//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func TestOperatorReviewSummaryReadsMatchingOwnerEvidence(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	dir, err := os.MkdirTemp("", "review-view-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(dir, "owner.sock")
	manifestPath := filepath.Join(dir, "manifest.json")
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var expired atomic.Bool
	var completed atomic.Bool
	var rejected atomic.Bool
	var verifiedRejection atomic.Bool
	retained := reviewSummaryCompletedAdmission(t, admission, source)
	rejection := admission
	rejectedProgress := *admission.Delivery
	rejectedProgress.Call.Stage = contracts.DeliveryVerify
	retainedRejection := contracts.DeliveryStageResult{
		Outcome: contracts.DeliveryRejected, Candidate: rejectedProgress.Call.Candidate,
		EvidenceSHA256: contracts.SHA256([]byte("retained verifier receipt")),
	}
	retainedRejection.CallSHA256, _ = contracts.Digest(rejectedProgress.Call)
	rejectedProgress.Receipt = &retainedRejection
	rejection.Delivery = &rejectedProgress
	var sourceReads atomic.Int32
	server, err := operator.BindWithViews(t.Context(), socket,
		func(_ context.Context, _ uint32, request operator.Request) (contracts.Admission, error) {
			if request.RunID != source.Run.RunID || request.Manifest.Scope != manifest.Scope {
				t.Errorf("unexpected operation or scope: %s %s", request.Operation, request.RunID)
				return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "unexpected operation")
			}
			if request.Operation == operator.FailedVerification && rejected.Load() &&
				request.EvidenceSHA256 == retainedRejection.EvidenceSHA256 {
				if verifiedRejection.Load() {
					return rejection, nil
				}
				return contracts.Admission{}, contracts.Reject(contracts.CodeEvidenceLost, "no retained verifier receipt")
			}
			if request.Operation != operator.Status {
				t.Errorf("unexpected operation: %s", request.Operation)
				return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "unexpected operation")
			}
			if rejected.Load() {
				return rejection, nil
			}
			if completed.Load() {
				return retained, nil
			}
			return admission, nil
		}, operator.ViewHandlers{ReviewSource: func(_ context.Context, request operator.Request) (contracts.OperatorReviewSource, error) {
			sourceReads.Add(1)
			if expired.Load() || request.RetainedHandoff != completed.Load() || request.EvidenceSHA256 != source.EvidenceSHA256 ||
				request.RunID != source.Run.RunID || request.Manifest.Scope != manifest.Scope {
				return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeConflict, "review input changed")
			}
			return source, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	serving := make(chan error, 1)
	go func() { serving <- server.Serve() }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-serving; err != nil {
			t.Error(err)
		}
	})
	base := []string{"operator", "review-summary", "--socket", socket, "--manifest", manifestPath, "--run-id", source.Run.RunID}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
		t.Fatalf("redacted summary exited %d: %s", code, &stderr)
	}
	if sourceReads.Load() != 1 {
		t.Fatal("default summary did not verify the live owner window")
	}
	for _, marker := range []string{manifest.Message, admission.Reason, source.Review.Bundle.RelativePath, "unified_diff", "print("} {
		if strings.Contains(stdout.String(), marker) {
			t.Errorf("redacted default summary leaked %q", marker)
		}
	}
	var got taskReviewSummary
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Diff.ReviewEvidenceSHA256 != source.EvidenceSHA256 ||
		got.Diff.Access != "review-source" || got.CandidateRevision != source.Review.CandidateRevision ||
		got.Decision != "awaiting_owner_review" {
		t.Fatalf("review summary did not bind the requested candidate: %+v %v", got, err)
	}
	args := append(base, "--include-source")
	stdout.Reset()
	stderr.Reset()
	got = taskReviewSummary{}
	if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("private summary exited %d: %s", code, &stderr)
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || sourceReads.Load() != 2 ||
		got.UnifiedDiffSHA256 != contracts.SHA256([]byte(got.UnifiedDiff)) ||
		!strings.Contains(got.UnifiedDiff, "\n-print('before')\n+print('after')\n") ||
		strings.Contains(stdout.String(), source.Review.Bundle.RelativePath) {
		t.Fatalf("private summary did not return only the matching diff: %+v %v", got, err)
	}
	expired.Store(true)
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
		t.Fatalf("expired summary exited %d: %s", code, &stderr)
	}
	got = taskReviewSummary{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "hold" ||
		got.Diff.Access != "unavailable" || got.Checks[0].Status != "unconfirmed" {
		t.Fatalf("expired owner window was presented as ready: %+v %v", got, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || sourceReads.Load() != 4 {
		t.Fatalf("stale review returned a diff: %d, %s", code, &stdout)
	}

	completed.Store(true)
	expired.Store(false)
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("completed handoff diff exited %d: %s", code, &stderr)
	}
	got = taskReviewSummary{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "local_handoff_recorded" ||
		got.Diff.Access != "retained-handoff" || got.UnifiedDiff == "" || got.HandoffEvidenceSHA256 != retained.Artifact.SHA256 {
		t.Fatalf("completed handoff did not verify retained source: %+v %v", got, err)
	}
	expired.Store(true) // The same source RPC refuses an unavailable retained bundle.
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
		t.Fatalf("summary with missing retained bundle exited %d: %s", code, &stderr)
	}
	got = taskReviewSummary{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "local_handoff_recorded" ||
		got.Diff.Access != "unavailable" || got.Checks[0].Name != "Retained handoff" || got.Checks[0].Status != "unconfirmed" || got.UnifiedDiff != "" {
		t.Fatalf("summary advertised an unavailable retained bundle: %+v %v", got, err)
	}

	rejected.Store(true)
	for _, status := range []string{"unconfirmed", "failed"} {
		verifiedRejection.Store(status == "failed")
		stdout.Reset()
		stderr.Reset()
		if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
			t.Fatalf("summary with rejected verification exited %d: %s", code, &stderr)
		}
		got = taskReviewSummary{}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "hold" ||
			got.Diff.Access != "unavailable" || got.Checks[0].Name != "Isolated behavioral verifier" ||
			got.Checks[0].Status != status || got.Checks[0].EvidenceSHA256 != retainedRejection.EvidenceSHA256 {
			t.Fatalf("rejected verification did not distinguish proven and unavailable evidence: %+v %v", got, err)
		}
	}
}
