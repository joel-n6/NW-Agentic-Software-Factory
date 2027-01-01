//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/dashboard"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func TestOperatorReviewSummaryReadsMatchingOwnerEvidence(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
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
	var stateChanged atomic.Bool
	var differentSourceState atomic.Bool
	var completed atomic.Bool
	var rejected atomic.Bool
	var verifiedRejection, denyRepair, otherScope atomic.Bool
	var fenceVerified atomic.Bool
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
	stopped := rejection
	stoppedProgress, stoppedReceipt := rejectedProgress, retainedRejection
	stopped.State, stoppedProgress.State = "STOPPED", "STOPPED"
	stoppedReceipt.Outcome = contracts.DeliveryStopped
	stoppedProgress.Receipt, stopped.Delivery = &stoppedReceipt, &stoppedProgress
	var cancelled atomic.Bool
	rejectedAdmission := func() contracts.Admission {
		if cancelled.Load() {
			return stopped
		}
		return rejection
	}
	var sourceReads atomic.Int32
	var changedList atomic.Value
	changedList.Store(func(*contracts.OperatorWork) {})
	server, err := operator.BindWithViews(t.Context(), socket,
		func(_ context.Context, _ uint32, request operator.Request) (contracts.Admission, error) {
			if request.RunID != source.Run.RunID || request.Manifest.Scope != manifest.Scope {
				t.Errorf("unexpected operation or scope: %s %s", request.Operation, request.RunID)
				return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "unexpected operation")
			}
			if request.Operation == operator.ExecutedVerification && rejected.Load() &&
				request.EvidenceSHA256 == retainedRejection.EvidenceSHA256 {
				if verifiedRejection.Load() {
					return rejectedAdmission(), nil
				}
				return contracts.Admission{}, contracts.Reject(contracts.CodeEvidenceLost, "no retained verifier receipt")
			}
			if request.Operation == operator.UnstartedVerification && rejected.Load() &&
				request.EvidenceSHA256 == retainedRejection.EvidenceSHA256 {
				if fenceVerified.Load() {
					return rejectedAdmission(), nil
				}
				return contracts.Admission{}, contracts.Reject(contracts.CodeEvidenceLost, "no retained verifier fence")
			}
			if request.Operation != operator.Status {
				t.Errorf("unexpected operation: %s", request.Operation)
				return contracts.Admission{}, contracts.Reject(contracts.CodeConflict, "unexpected operation")
			}
			if rejected.Load() {
				return rejectedAdmission(), nil
			}
			if completed.Load() {
				return retained, nil
			}
			return admission, nil
		}, operator.ViewHandlers{List: func(context.Context, string) (contracts.OperatorWorkPage, error) {
			now := time.Now().UTC()
			deadline := now.Add(time.Minute)
			if expired.Load() {
				deadline = now.Add(-time.Minute)
			}
			remaining := 1
			item := contracts.OperatorWork{DeliveryStage: contracts.DeliveryVerify, Verification: "failed", BuildAttempt: 1, FurtherBuilds: &remaining,
				SubmissionID: manifest.SubmissionID, TaskID: manifest.TaskID, IssuedAt: now, Run: source.Run,
				State: "waiting-for-review", Reason: "verification failed", Deadline: &deadline, RequestSHA256: admission.RequestDigest,
				CandidateRevision: retainedRejection.Candidate, EvidenceSHA256: retainedRejection.EvidenceSHA256, PermittedNextActions: []string{"cancel"}}
			if !denyRepair.Load() {
				item.PermittedNextActions = append(item.PermittedNextActions, contracts.DeliveryRepair)
			}
			changedList.Load().(func(*contracts.OperatorWork))(&item)
			scope := manifest.Scope
			if otherScope.Load() {
				scope.RepositoryID = "another"
			}
			return contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: scope, EpochID: manifest.EpochID, Items: []contracts.OperatorWork{item}}, nil
		}, ReviewSource: func(_ context.Context, request operator.Request) (contracts.OperatorReviewSource, error) {
			sourceReads.Add(1)
			if expired.Load() || request.RetainedHandoff != completed.Load() || request.EvidenceSHA256 != source.EvidenceSHA256 ||
				request.RunID != source.Run.RunID || request.Manifest.Scope != manifest.Scope {
				return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeConflict, "review input changed")
			}
			if request.Operation == operator.ReviewSummarySource {
				result := source
				ready := true
				result.VerifierEvidenceReady = &ready
				result.ReviewStateChanged = stateChanged.Load()
				result.CurrentReviewState = admission.State
				if differentSourceState.Load() {
					result.CurrentReviewState = "WAITING_CLARIFICATION"
				}
				return result, nil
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
	for _, betweenCalls := range []bool{false, true} {
		stateChanged.Store(!betweenCalls)
		differentSourceState.Store(betweenCalls)
		stdout.Reset()
		stderr.Reset()
		if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
			t.Fatalf("changed review state hid its verified diff: %d, %s", code, &stderr)
		}
		got = taskReviewSummary{}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "hold" ||
			got.UnifiedDiff == "" || checkInReview(got, ownerDecisionCheck).Status != "unconfirmed" ||
			!strings.Contains(checkInReview(got, ownerDecisionCheck).Detail, "state changed") {
			t.Fatalf("racing owner state retained an outdated decision: %+v %v", got, err)
		}
	}
	stateChanged.Store(false)
	differentSourceState.Store(false)
	expired.Store(true)
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
		t.Fatalf("expired summary exited %d: %s", code, &stderr)
	}
	got = taskReviewSummary{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "hold" ||
		got.Diff.Access != "unavailable" || got.Checks[0].Name != gitReviewSourceCheck || got.Checks[0].Status != "unconfirmed" ||
		got.Checks[0].EvidenceSHA256 != source.Review.Bundle.SHA256 ||
		got.Checks[1].Name != ownerDecisionCheck || got.Checks[1].Status != "pending" {
		t.Fatalf("expired owner window was presented as ready: %+v %v", got, err)
	}
	if recorded := checkInReview(got, gitReviewCheck); recorded.Status != "passed" || recorded.EvidenceSHA256 != source.EvidenceSHA256 {
		t.Fatalf("the missing live source obscured the recorded Git result: %+v", got)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || sourceReads.Load() != 6 {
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
		checkInReview(got, ownerDecisionCheck).OwnerAction != "approve_handoff" || got.Diff.Access != "retained-handoff" || got.UnifiedDiff == "" || got.HandoffEvidenceSHA256 != retained.Artifact.SHA256 {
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
		checkInReview(got, ownerDecisionCheck).OwnerAction != "" || got.Diff.Access != "unavailable" || got.Checks[0].Name != "Retained handoff" || got.Checks[0].Status != "unconfirmed" || got.UnifiedDiff != "" {
		t.Fatalf("summary advertised an unavailable retained bundle: %+v %v", got, err)
	}

	rejected.Store(true)
	for _, test := range []struct {
		status    string
		cancelled bool
	}{{"unconfirmed", false}, {"failed", false}, {"not_run", false}, {"unconfirmed", true}, {"not_run", true}, {"stopped", true}} {
		cancelled.Store(test.cancelled)
		verifiedRejection.Store(test.status == "failed" || test.status == "stopped")
		fenceVerified.Store(test.status == "not_run")
		stdout.Reset()
		stderr.Reset()
		if code := run(t.Context(), base, &stdout, &stderr); code != 0 {
			t.Fatalf("summary with rejected verification exited %d: %s", code, &stderr)
		}
		got = taskReviewSummary{}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Decision != "hold" ||
			got.Diff.Access != "unavailable" || got.Checks[0].Name != "Isolated behavioral verifier" ||
			got.Checks[0].Status != test.status || got.Checks[0].EvidenceSHA256 != retainedRejection.EvidenceSHA256 {
			t.Fatalf("rejected verification did not distinguish proven and unavailable evidence: %+v %v", got, err)
		}
	}
	rejected.Store(false)
	completed.Store(false)
	expired.Store(false)
	t.Run("unsigned draft", func(t *testing.T) {
		cancelled.Store(false)
		verifiedRejection.Store(false)
		fenceVerified.Store(false)
		defer rejected.Store(false)
		path := filepath.Join(dir, "decision.json")
		write := func(file string) int {
			t.Helper()
			stdout.Reset()
			stderr.Reset()
			return run(t.Context(), append(base, "--decision-draft", file), &stdout, &stderr)
		}
		for _, flag := range []*atomic.Bool{&expired, &completed, &stateChanged, &differentSourceState, &rejected} {
			flag.Store(true)
			if write(path) == 0 {
				t.Fatal("draft accepted unavailable review")
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("failed request left a file: %v", err)
			}
			flag.Store(false)
		}
		rejected.Store(true)
		verifiedRejection.Store(true)
		repairPath := filepath.Join(dir, "repair-draft.json")
		for _, flag := range []*atomic.Bool{&expired, &denyRepair, &otherScope} {
			flag.Store(true)
			if write(repairPath) == 0 {
				t.Fatal("prepared an ineligible repair")
			}
			flag.Store(false)
		}
		for name, change := range map[string]func(*contracts.OperatorWork){
			"changed stage":            func(w *contracts.OperatorWork) { w.DeliveryStage = contracts.DeliveryReview },
			"later attempt":            func(w *contracts.OperatorWork) { w.BuildAttempt = 2 },
			"unconfirmed verification": func(w *contracts.OperatorWork) { w.Verification = "unconfirmed" },
			"unknown allowance":        func(w *contracts.OperatorWork) { w.FurtherBuilds = nil },
			"exhausted allowance":      func(w *contracts.OperatorWork) { *w.FurtherBuilds = 0 },
			"conflicting approval": func(w *contracts.OperatorWork) {
				w.PermittedNextActions = append(w.PermittedNextActions, contracts.DeliveryApprove)
			},
		} {
			t.Run(name, func(t *testing.T) {
				changedList.Store(change)
				defer changedList.Store(func(*contracts.OperatorWork) {})
				file := filepath.Join(dir, name+".json")
				if write(file) == 0 {
					t.Error("prepared draft despite conflicting current status")
				}
				if _, err := os.Lstat(file); !os.IsNotExist(err) {
					t.Errorf("unexpected draft: %v", err)
				}
			})
		}
		if write(repairPath) != 0 {
			t.Fatal(stderr.String())
		}
		raw, err := os.ReadFile(repairPath)
		var repair contracts.OperatorReview
		if err != nil || json.Unmarshal(raw, &repair) != nil || repair.Decision.EvidenceSHA256 != retainedRejection.EvidenceSHA256 || repair.Validate() == nil {
			t.Fatal("wrong repair draft", err)
		}
		rejected.Store(false)
		verifiedRejection.Store(false)
		if write(path) != 0 {
			t.Fatal(stderr.String())
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("not private", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := contracts.DeliveryDecision{Run: source.Run, RequestSHA256: admission.RequestDigest, Candidate: source.Review.CandidateRevision, EvidenceSHA256: source.EvidenceSHA256}
		var review contracts.OperatorReview
		if err := json.Unmarshal(data, &review); err != nil || review.Decision != want || review.Findings != "" || review.Validate() == nil ||
			!bytes.Contains(data, []byte(`"findings": ""`)) || bytes.Contains(data, []byte(source.After)) || bytes.Contains(stdout.Bytes(), []byte("decision_id")) {
			t.Fatal("draft or report was not scoped and unsigned", err)
		}
		if write(path) == 0 {
			t.Fatal("overwrote draft")
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		if write(link) == 0 {
			t.Fatal("followed link")
		}
		shared := t.TempDir()
		if err := os.Chmod(shared, 0755); err != nil {
			t.Fatal(err)
		}
		if write(filepath.Join(shared, "draft")) == 0 {
			t.Fatal("accepted shared directory")
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(data, after) {
			t.Fatal("changed original draft")
		}
	})
	readers, err := consoleEvidenceReaders([]string{manifestPath}, false)
	if err != nil {
		t.Fatal(err)
	}
	reader := readers.Review
	target := dashboard.ReviewTarget{RequestSHA256: admission.RequestDigest, RunID: source.Run.RunID,
		Candidate: source.Review.CandidateRevision, EvidenceSHA256: source.EvidenceSHA256}
	evidence, err := reader(t.Context(), socket, target)
	if report, ok := evidence.(taskReviewSummary); err != nil || !ok ||
		!strings.Contains(report.UnifiedDiff, "\n-print('before')\n+print('after')\n") {
		t.Fatalf("browser reader failed to reuse exact owner evidence: %v", err)
	}
	target.EvidenceSHA256 = manifest.BaseRevision
	if evidence, err := reader(t.Context(), socket, target); err == nil || evidence != nil {
		t.Fatal("browser reader accepted a different evidence digest")
	}
	target.EvidenceSHA256 = source.EvidenceSHA256
	expired.Store(true)
	if evidence, err := reader(t.Context(), socket, target); err == nil || evidence != nil {
		t.Fatal("browser reader returned source for an expired review")
	}
}

// The legacy daemon rejects the new operation before it reaches the
// enrolled task handler, so this fixture uses the legacy wire response.
func TestOperatorReviewSummaryLegacySource(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	dir, err := os.MkdirTemp("", "review-legacy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "owner.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	var expired atomic.Bool
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request operator.Request
		body := map[string]any{"schema_version": contracts.Version}
		if r.URL.Path != "/v1/operate" || json.NewDecoder(r.Body).Decode(&request) != nil ||
			request.Manifest.Scope != manifest.Scope || request.Manifest.TaskID != manifest.TaskID || request.RunID != source.Run.RunID {
			t.Error("unexpected request to legacy daemon")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch request.Operation {
		case operator.Status:
			body["admission"] = admission
		case operator.ReviewSummarySource, operator.ReviewSource:
			reads.Add(1)
			if request.EvidenceSHA256 != source.EvidenceSHA256 || request.RetainedHandoff {
				t.Error("unexpected review evidence requested")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.Operation == operator.ReviewSummarySource {
				w.WriteHeader(http.StatusBadRequest)
				body["error"] = map[string]string{"code": contracts.CodeInvalid, "message": "invalid bounded operator request"}
			} else if expired.Load() {
				w.WriteHeader(http.StatusConflict)
				body["error"] = map[string]string{"code": contracts.CodeConflict, "message": "review input changed"}
			} else {
				body["review_source"] = source
			}
		default:
			t.Errorf("unexpected legacy operation %q", request.Operation)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	})}
	serving := make(chan error, 1)
	go func() { serving <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-serving; err != http.ErrServerClosed {
			t.Error(err)
		}
	})
	request := operator.Request{SchemaVersion: contracts.Version, Manifest: manifest, RunID: source.Run.RunID}
	report, err := readReviewSummary(t.Context(), socket, request, true)
	if err != nil || report.Decision != "hold" ||
		!strings.Contains(report.UnifiedDiff, "\n-print('before')\n+print('after')\n") || reads.Load() != 2 {
		t.Fatalf("legacy daemon did not return a held report with the exact Git diff: %+v %v", report, err)
	}
	statuses := make(map[string]string)
	for _, check := range report.Checks {
		statuses[check.Name] = check.Status
	}
	if statuses[ownerDecisionCheck] != "unconfirmed" || statuses["Retained verifier evidence"] != "unconfirmed" ||
		statuses[gitReviewSourceCheck] != "passed" {
		t.Fatalf("legacy daemon presented unavailable evidence as confirmed: %+v", statuses)
	}
	expired.Store(true)
	if report, err := readReviewSummary(t.Context(), socket, request, true); err == nil || report.UnifiedDiff != "" {
		t.Fatal("reader returned legacy source for an expired review")
	}
}

func TestServiceHandoffSummaryRequiresRestoredEvidence(t *testing.T) {
	m, pending, source := reviewSummaryFixture(t)
	source.Review.File = contracts.RepairTrialFile
	source.EvidenceSHA256, _ = contracts.Digest(source.Review)
	done := reviewSummaryCompletedAdmission(t, pending, source)
	c, r := &done.Delivery.Call, done.Delivery.Receipt
	c.File, c.Decision = source.Review.File, nil
	s := contracts.LocalHandoffStatement{Purpose: "nwaf-local-handoff-v1", Principal: "review-service", SettingsRevision: contracts.SHA256([]byte("settings")),
		Scope: c.Scope, Run: c.Run, ManifestSHA256: c.RequestSHA256, Attempt: c.Attempt,
		BaseRevision: c.BaseRevision, ParentRevision: c.BaseRevision, Candidate: c.Candidate,
		PendingSHA256: contracts.SHA256([]byte("pending")), EvidenceSHA256: source.EvidenceSHA256,
		BundleSHA256: source.Review.Bundle.SHA256, AuthorizedAt: c.IssuedAt, Deadline: c.Deadline}
	c.ServiceHandoff = &contracts.LocalHandoffDecision{Statement: s, Signature: "private-synthetic-signature"}
	r.Review, r.EvidenceSHA256 = &source.Review, source.EvidenceSHA256
	r.CallSHA256, _ = contracts.Digest(*c)
	if c.Validate() != nil || c.CheckResult(*r) != nil {
		t.Fatal("invalid summary fixture")
	}
	for _, tc := range []struct{ state, want string }{
		{"RUNNING", "service_handoff_pending"}, {"UNKNOWN", "service_handoff_unconfirmed"},
		{"STOPPED", "hold"}, {"FAILED", "hold"}, {"SUCCEEDED", "local_handoff_recorded"},
	} {
		a, p := done, *done.Delivery
		a.State, p.State, a.Delivery = tc.state, tc.state, &p
		summary := summarizeReview(m, a)
		check := checkInReview(summary, serviceDecisionCheck)
		if summary.Decision != tc.want || check.Status != "unconfirmed" || check.ServicePrincipal != "" || check.OwnerAction != "" ||
			checkInReview(summary, ownerDecisionCheck).Name != "" {
			t.Fatalf("attributed unverified %s service handoff: %+v", tc.state, summary)
		}
	}

	// The RPC stands in for an enrolled daemon that has rechecked the
	// retained proof. Distinguish its successful read from initial status.
	path, err := os.MkdirTemp("", "service-view-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(path)
	socket := filepath.Join(path, "owner.sock")
	var missing atomic.Bool
	server, err := operator.BindWithViews(t.Context(), socket, func(context.Context, uint32, operator.Request) (contracts.Admission, error) {
		return done, nil
	}, operator.ViewHandlers{ReviewSource: func(_ context.Context, req operator.Request) (contracts.OperatorReviewSource, error) {
		if !req.RetainedHandoff || req.RunID != source.Run.RunID || req.EvidenceSHA256 != source.EvidenceSHA256 || missing.Load() {
			return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeEvidenceLost, "service record unavailable")
		}
		return source, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	serving := make(chan error, 1)
	go func() { serving <- server.Serve() }()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-serving; err != nil {
			t.Error(err)
		}
	}()
	for _, absent := range []bool{true, false, true} {
		missing.Store(absent)
		report, err := readReviewSummary(t.Context(), socket, operator.Request{SchemaVersion: contracts.Version, Manifest: m, RunID: done.Run.RunID}, false)
		if err != nil {
			t.Fatal(err)
		}
		check := checkInReview(report, serviceDecisionCheck)
		data, err := json.Marshal(report)
		if err != nil || bytes.Contains(data, []byte("private")) || check.OwnerAction != "" || checkInReview(report, ownerDecisionCheck).Name != "" {
			t.Fatalf("incorrect service attribution or disclosure: %s", data)
		}
		if absent {
			if check.Status != "unconfirmed" || check.ServicePrincipal != "" || check.SettingsRevision != "" || report.Diff.Access != "unavailable" {
				t.Fatalf("promoted missing service evidence: %s", data)
			}
		} else if check.Status != "passed" || check.ServicePrincipal != s.Principal || check.SettingsRevision != s.SettingsRevision ||
			!contracts.IsDigest(check.EvidenceSHA256) || report.Diff.Access != retainedHandoffDiff {
			t.Fatalf("missing verified service evidence: %s", data)
		}
	}
}
