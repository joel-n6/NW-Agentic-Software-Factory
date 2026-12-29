//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

const restoreReviewFindings = "Synthetic review for the cold restart test."
const restoreClarificationAnswer = "Synthetic owner continues the exact verified candidate."

func TestColdDeliveryRestore(t *testing.T) {
	t.Run("with-clarification", func(t *testing.T) { coldDeliveryRestore(t, true) })
	t.Run("without-clarification", func(t *testing.T) { coldDeliveryRestore(t, false) })
}

func coldDeliveryRestore(t *testing.T, clarify bool) {
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	defer stop()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	binary := filepath.Join(work, "factory")
	command(t, repo, "go", "build", "-o", binary, "./cmd/factory")
	ports := chooseTemporalFixturePorts(t)
	port := ports.grpc
	address := net.JoinHostPort("127.0.0.1", port)
	server := func() *process {
		return startTemporal(t, ctx, repo, filepath.Join(work, "temporal"), ports)
	}
	first := server()
	c := dial(t, ctx, address)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", address,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())
	target := prepareRestoreDelivery(t, work, binary, port, clarify)
	saved := completeRestoreDelivery(t, ctx, work, binary, target)
	enrollment := read[contracts.Enrollment](t, target.Enrollment)
	receipt := read[contracts.EnrollmentReceipt](t, target.Receipt)
	root := filepath.Join(work, "candidates")
	checkpoint := filepath.Join(work, "checkpoint.json")
	write(t, checkpoint, saved)
	c.Close()
	first.stop(t, syscall.SIGTERM)
	server()
	readOnlyClient := dial(t, ctx, address)
	parent := contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}
	parentBefore := history(t, ctx, readOnlyClient, parent)
	childBefore := history(t, ctx, readOnlyClient, saved.Run)
	verifyDeliveryReplay(t, parentBefore)
	verifyDeliveryReplay(t, childBefore)
	captureDeliveryReplay(t, "admission-after-handoff", parentBefore)
	captureDeliveryReplay(t, "completed-delivery", childBefore)

	bundle := filepath.Join(root, filepath.FromSlash(saved.Delivery.Receipt.Review.Bundle.RelativePath))
	attempt := filepath.Dir(filepath.Dir(bundle))
	before, err := os.Stat(attempt)
	if err != nil {
		t.Fatal(err)
	}
	restore := []string{"restore-check", "--enrollment", target.Enrollment, "--receipt", target.Receipt,
		"--manifest", target.Manifest, "--checkpoint", checkpoint, "--candidate-root", root}
	result := decode[contracts.Admission](t, command(t, work, binary, restore...))
	if !reflect.DeepEqual(result, saved) {
		t.Fatalf("terminal handoff differed after cold restart: %+v", result)
	}
	publisher, err := control.Open(ctx, enrollment)
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	calls := 0
	visit := func(_ context.Context, bare, format string) error {
		calls++
		tree := strings.TrimSpace(string(command(t, bare, "git", "rev-parse", saved.Delivery.Call.Candidate+"^{tree}")))
		if tree != saved.Delivery.Receipt.Review.Tree || format != "sha256" {
			return errors.New("publisher received different Git objects than the verified review")
		}
		return nil
	}
	if err := publisher.WithReviewedHandoff(ctx, receipt, read[contracts.Manifest](t, target.Manifest), saved, root, visit); err != nil || calls != 1 {
		t.Fatalf("verified handoff did not reach the publisher: calls=%d, err=%v", calls, err)
	}
	after, err := os.Stat(attempt)
	if err != nil || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("cold inspection modified the retained candidate directory: %v", err)
	}

	original, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	putDeliveryFixtureFile(t, bundle, append(original, []byte("changed")...))
	if err := publisher.WithReviewedHandoff(ctx, receipt, read[contracts.Manifest](t, target.Manifest), saved, root, visit); err == nil || calls != 1 {
		t.Fatalf("tampered handoff reached publication: calls=%d, err=%v", calls, err)
	}
	if out, err := invoke(ctx, work, binary, restore...); err == nil {
		t.Fatalf("tampered bundle passed cold inspection: %s", out)
	}
	putDeliveryFixtureFile(t, bundle, original)
	evidenceFile := filepath.Join(enrollment.EvidenceRoot, filepath.FromSlash(saved.Artifact.RelativePath))
	original, err = os.ReadFile(evidenceFile)
	if err != nil {
		t.Fatal(err)
	}
	putDeliveryFixtureFile(t, evidenceFile, append(original, []byte("changed")...))
	reject(t, work, contracts.CodeEvidenceLost, binary, restore...)
	putDeliveryFixtureFile(t, evidenceFile, original)

	approvalDigest, err := contracts.Digest(saved.Delivery.Call.Decision)
	if err != nil {
		t.Fatal(err)
	}
	approvalFiles, err := filepath.Glob(filepath.Join(enrollment.EvidenceRoot, "*", "review-"+approvalDigest, "evidence.json"))
	if err != nil || len(approvalFiles) != 1 {
		t.Fatalf("expected the selected final approval findings file: %v", err)
	}
	approvalFile := approvalFiles[0]
	approval, err := os.ReadFile(approvalFile)
	if err != nil {
		t.Fatal(err)
	}
	changedApproval := strings.Replace(string(approval), restoreReviewFindings, "Changed findings with the old digest.", 1)
	if changedApproval == string(approval) {
		t.Fatal("did not alter the retained findings")
	}
	putDeliveryFixtureFile(t, approvalFile, []byte(changedApproval))
	reject(t, work, contracts.CodeEvidenceLost, binary, restore...)
	putDeliveryFixtureFile(t, approvalFile, []byte(strings.Replace(string(approval), restoreReviewFindings, "", 1)))
	reject(t, work, contracts.CodeEvidenceLost, binary, restore...)
	if err := os.Remove(approvalFile); err != nil {
		t.Fatal(err)
	}
	reject(t, work, contracts.CodeEvidenceLost, binary, restore...)
	putDeliveryFixtureFile(t, approvalFile, approval)
	if got := decode[contracts.Admission](t, command(t, work, binary, restore...)); !reflect.DeepEqual(got, saved) {
		t.Fatal("verified approval did not recover the original result")
	}

	if clarify {
		records, err := filepath.Glob(filepath.Join(enrollment.EvidenceRoot, "*", "clarification-*", "evidence.json"))
		if err != nil || len(records) != 1 {
			t.Fatalf("expected one exact clarification evidence file: %v", err)
		}
		original, err = os.ReadFile(records[0])
		if err != nil {
			t.Fatal(err)
		}
		putDeliveryFixtureFile(t, records[0], append(original, []byte("changed")...))
		reject(t, work, contracts.CodeEvidenceLost, binary, restore...)
		putDeliveryFixtureFile(t, records[0], original)
	}

	changed := saved
	staged := *saved.Delivery
	changed.Delivery = &staged
	staged.Call.Candidate = enrollment.BaseRevision
	write(t, checkpoint, changed)
	reject(t, work, contracts.CodeConflict, binary, restore...)

	foreign := saved
	foreign.Run.RunID = "7d66e55f-398c-4732-9923-b21d0d41e889"
	write(t, checkpoint, foreign)
	reject(t, work, contracts.CodeMissingLineage, binary, restore...)
	write(t, checkpoint, saved)
	if !parentBefore.Equal(history(t, ctx, readOnlyClient, parent)) ||
		!childBefore.Equal(history(t, ctx, readOnlyClient, saved.Run)) {
		t.Fatal("cold restore changed persisted history")
	}
}

func putDeliveryFixtureFile(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func prepareRestoreDelivery(t *testing.T, work, binary, port string, clarify bool) fixture.Target {
	t.Helper()
	return prepareRestoreDeliveryWith(t, work, binary, port, clarify, contracts.CheckFixturePath, nil)
}

func prepareRestoreDeliveryWith(t *testing.T, work, binary, port string, clarify bool, taskFile string,
	bind func(*contracts.Enrollment, *contracts.Manifest)) fixture.Target {
	t.Helper()
	pair := decode[fixture.Pair](t, command(t, work, binary, "fixture", "--dir", filepath.Join(work, "sources"),
		"--object-format", "sha256", "--port", port))
	target := pair.Repositories[0]
	file := filepath.Join(target.Repository, taskFile)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	putDeliveryFixtureFile(t, file, []byte("def clamp_percent(value):\n    return value\n"))
	command(t, target.Repository, "git", "add", taskFile)
	command(t, target.Repository, "git", "-c", "user.name=Restore Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "-qm", "Add synthetic clamp base")
	enrollment := read[contracts.Enrollment](t, target.Enrollment)
	enrollment.BaseRevision = strings.TrimSpace(string(command(t, target.Repository, "git", "rev-parse", "HEAD")))
	enrollment.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("offline restore fixture"))}
	enrollment.TaskQueue = contracts.ExpectedDeliveryTaskQueue(enrollment.EvidenceRoot, enrollment.Scope, *enrollment.Delivery)
	manifest := read[contracts.Manifest](t, target.Manifest)
	manifest.DeliverCandidate, manifest.RequireClarification, manifest.DelaySeconds, manifest.BaseRevision = true, clarify, 0, enrollment.BaseRevision
	if bind != nil {
		bind(&enrollment, &manifest)
	}
	write(t, target.Enrollment, enrollment)
	write(t, target.Manifest, manifest)
	root := filepath.Join(work, "candidates")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	command(t, work, binary, "enroll", "--enrollment", target.Enrollment, "--receipt", target.Receipt)
	return target
}

func completeRestoreDelivery(t *testing.T, ctx context.Context, work, binary string, target fixture.Target) contracts.Admission {
	t.Helper()
	enrollment := read[contracts.Enrollment](t, target.Enrollment)
	manifest := read[contracts.Manifest](t, target.Manifest)
	root := filepath.Join(work, "candidates")
	// The activities are test doubles. The admitted workflow, evidence
	// persistence, isolated Git snapshot and server restart are real.
	owner, err := control.Open(ctx, enrollment)
	if err != nil {
		t.Fatal(err)
	}
	poller, stopPoller := context.WithCancel(ctx)
	serving := make(chan error, 1)
	t.Cleanup(func() {
		stopPoller()
		if err := <-serving; err != nil {
			t.Error(err)
		}
		owner.Close()
	})
	go func() {
		defer close(serving)
		serving <- owner.ServeDelivery(poller, enrollment.Delivery.ConfigSHA256, &restoreDeliveryFixture{enrollment: enrollment, root: root})
	}()
	args := func(operation string) []string {
		return []string{operation, "--enrollment", target.Enrollment, "--receipt", target.Receipt, "--manifest", target.Manifest}
	}
	admitted := decode[contracts.Admission](t, command(t, work, binary, args("submit")...))
	receipt := read[contracts.EnrollmentReceipt](t, target.Receipt)
	var waiting, saved contracts.Admission
	expectedRequest, digestErr := contracts.Digest(manifest)
	if digestErr != nil || admitted.RequestDigest != expectedRequest {
		t.Fatal("admission digest mismatch")
	}
	var question contracts.ClarificationQuestion
	if manifest.RequireClarification {
		until(t, ctx, 20*time.Second, "exact clarification to become available", func() bool {
			waiting = decode[contracts.Admission](t, command(t, work, binary, args("status")...))
			return waiting.State == "WAITING_CLARIFICATION" && waiting.Delivery != nil && waiting.Delivery.Question != nil
		})
		question = *waiting.Delivery.Question
		if question.Run != admitted.Run || question.RequestSHA256 != expectedRequest || question.Attempt != 1 || question.ConfigSHA256 != enrollment.Delivery.ConfigSHA256 {
			t.Fatal("question context mismatch")
		}
		notes := restoreClarificationAnswer
		if _, err := owner.SubmitClarification(ctx, receipt, manifest, waiting.Run.RunID, uint32(os.Geteuid()), contracts.OperatorClarification{
			Reply: contracts.ClarificationReply{ID: "cold-test-reply", Action: contracts.ContinueCandidate,
				QuestionSHA256: waiting.Delivery.QuestionSHA256, NotesSHA256: contracts.SHA256([]byte(notes))},
			Notes: notes,
		}); err != nil {
			t.Fatal(err)
		}
	}

	until(t, ctx, 20*time.Second, "review input to become available", func() bool {
		waiting = decode[contracts.Admission](t, command(t, work, binary, args("status")...))
		return waiting.State == "WAITING_DECISION" && waiting.Delivery != nil
	})
	if os.Getenv(deliveryReplayCapture) != "" {
		historyClient := dial(t, ctx, enrollment.TemporalAddress)
		defer historyClient.Close()
		pendingHistory := history(t, ctx, historyClient, waiting.Run)
		verifyDeliveryReplay(t, pendingHistory)
		captureDeliveryReplay(t, "pending-delivery", pendingHistory)
	}
	review := waiting.Delivery.Receipt
	if manifest.RequireClarification {
		if waiting.Run != question.Run || waiting.RequestDigest != expectedRequest || waiting.Delivery.Call.Attempt != question.Attempt || review.Candidate != question.Candidate || review.EvidenceSHA256 != question.ReviewSHA256 {
			t.Fatal("clarification changed pending review")
		}
	}
	if _, err := owner.SubmitOperatorReview(ctx, receipt, manifest, waiting.Run.RunID, uint32(os.Geteuid()), contracts.OperatorReview{
		Findings: restoreReviewFindings, Decision: contracts.DeliveryDecision{
			ID: "synthetic-review", Action: contracts.DeliveryApprove, Run: waiting.Run,
			RequestSHA256: waiting.RequestDigest, Candidate: review.Candidate, EvidenceSHA256: review.EvidenceSHA256,
			FindingsSHA256: contracts.SHA256([]byte(restoreReviewFindings)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	until(t, ctx, 20*time.Second, "admission to record the handoff evidence", func() bool {
		saved = decode[contracts.Admission](t, command(t, work, binary, args("status")...))
		return saved.State == "SUCCEEDED" && saved.Artifact != nil
	})
	if saved.Run != admitted.Run || saved.Delivery.Receipt.Review == nil {
		t.Fatal("test fixture did not deliver the exact admitted run")
	}
	redacted, err := owner.OperatorExport(ctx, receipt, manifest, saved.Run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	reviewInput := saved.Delivery.Receipt.Review
	after, digestErr := contracts.Digest(read[contracts.Manifest](t, target.Manifest))
	if digestErr != nil || after != expectedRequest || saved.RequestDigest != expectedRequest {
		t.Fatal("changed admitted task")
	}
	if manifest.RequireClarification && (reviewInput.CandidateRevision != question.Candidate || len(saved.Delivery.Clarifications) != 1) {
		t.Fatal("changed candidate or clarification count")
	}
	t.Logf("exact request and handoff verified, clarification=%v", manifest.RequireClarification)
	if redacted.EvidenceSHA256 != saved.Artifact.SHA256 || redacted.Delivery == nil ||
		redacted.Delivery.CandidateRevision != reviewInput.CandidateRevision ||
		redacted.Delivery.RecordedVerificationSHA256 != reviewInput.VerificationSHA256 ||
		redacted.Delivery.RecordedBundleSHA256 != reviewInput.Bundle.SHA256 {
		t.Fatalf("export did not preserve exact evidence identities: %+v", redacted)
	}
	exportJSON, err := json.Marshal(redacted)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{restoreReviewFindings, restoreClarificationAnswer,
		contracts.SHA256([]byte(restoreReviewFindings)), contracts.SHA256([]byte(restoreClarificationAnswer)),
		reviewInput.Bundle.RelativePath, saved.Artifact.RelativePath} {
		if strings.Contains(string(exportJSON), private) {
			t.Fatalf("export contains private delivery metadata: %s", exportJSON)
		}
	}
	// The hot export reports recorded handoff hashes. Cold restore separately
	// verifies the retained bundle, so removing this test bundle does not make
	// the hot projection claim it has read bytes it never opened.
	func() {
		bundle := filepath.Join(work, "candidates", filepath.FromSlash(reviewInput.Bundle.RelativePath))
		savedBundle := bundle + ".held"
		if err := os.Rename(bundle, savedBundle); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Rename(savedBundle, bundle); err != nil {
				t.Errorf("restore test bundle: %v", err)
			}
		}()
		out, err := owner.OperatorExport(ctx, receipt, manifest, saved.Run.RunID)
		if err != nil || !reflect.DeepEqual(redacted, out) {
			t.Fatalf("hot export changed recorded evidence when only the snapshot was absent: %v", err)
		}
	}()
	stopPoller()
	if err := <-serving; err != nil {
		t.Fatal(err)
	}
	return saved
}

// TestSeedPhysicalDelivery is called by the optional PostgreSQL drill. Its
// setup and delivery phases allow a physical copy between parent and child.
func TestSeedPhysicalDelivery(t *testing.T) {
	root, phase := os.Getenv("FACTORY_TEST_PG_DELIVERY_ROOT"), os.Getenv("FACTORY_TEST_PG_DELIVERY_PHASE")
	if root == "" && phase == "" {
		t.Skip("run the optional PostgreSQL delivery drill")
	}
	tmp, err := filepath.EvalSymlinks("/tmp")
	canonical, rootErr := filepath.EvalSymlinks(root)
	if err != nil || rootErr != nil || canonical != root || filepath.Dir(root) != tmp ||
		!strings.HasPrefix(filepath.Base(root), "factory-pg-") {
		t.Fatal("seed requires the drill's canonical disposable directory")
	}
	binary, port := os.Getenv("FACTORY_TEST_PG_DELIVERY_FACTORY"), os.Getenv("FACTORY_TEST_PG_DELIVERY_PORT")
	if !filepath.IsAbs(binary) || port == "" {
		t.Fatal("seed requires the absolute factory path and disposable port")
	}
	targetPath := filepath.Join(root, "delivery-target.json")
	switch phase {
	case "enroll":
		write(t, targetPath, prepareRestoreDelivery(t, root, binary, port, true))
	case "deliver":
		ctx, stop := context.WithTimeout(t.Context(), 75*time.Second)
		defer stop()
		target := read[fixture.Target](t, targetPath)
		write(t, filepath.Join(root, "delivery-checkpoint.json"), completeRestoreDelivery(t, ctx, root, binary, target))
	default:
		t.Fatal("invalid synthetic delivery phase")
	}
}

type restoreDeliveryFixture struct {
	enrollment contracts.Enrollment
	root       string
	review     *contracts.DeliveryReviewInput
}

func (f *restoreDeliveryFixture) Advance(ctx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	c := step.Call
	digest, _ := contracts.Digest(c)
	result := contracts.DeliveryStageResult{CallSHA256: digest, Outcome: contracts.DeliveryAccepted, Candidate: c.Candidate, EvidenceSHA256: digest}
	ref := contracts.LaunchRef{Scope: c.Scope, Run: c.Run, StepID: "builder", AttemptID: "one", LaunchID: "clamp"}
	switch c.Stage {
	case contracts.DeliveryBuild, contracts.DeliveryVerify:
		return result, nil
	case contracts.DeliveryCommit:
		workspace, err := candidate.Prepare(ctx, f.root, f.enrollment, ref)
		if err != nil {
			return result, err
		}
		proposal := []byte("def clamp_percent(value):\n    return max(0, min(100, value))\n")
		scope := candidate.ProposalScope{SchemaVersion: contracts.Version, Launch: ref,
			EnrollmentSHA256: workspace.Binding.EnrollmentSHA256, WorkspaceSHA256: workspace.WorkspaceSHA256,
			BaseRevision: f.enrollment.BaseRevision, BaseTree: workspace.Tree, File: contracts.CheckFixturePath,
			PreimageSHA256: contracts.SHA256([]byte("def clamp_percent(value):\n    return value\n"))}
		applied, err := candidate.ApplyProposal(ctx, f.root, f.enrollment, ref, scope,
			candidate.ProposalArtifact{Launch: ref, Text: proposal, SHA256: contracts.SHA256(proposal), Source: candidate.OperatorProposal})
		if err != nil {
			return result, err
		}
		result.Candidate = applied.CandidateRevision
		return result, nil
	case contracts.DeliveryReview:
		snapshot, err := candidate.Snapshot(ctx, f.root, f.enrollment, ref, c.Candidate)
		if err != nil {
			return result, err
		}
		path, err := filepath.Rel(f.root, filepath.Join(snapshot.Directory, "candidate.bundle"))
		if err != nil {
			return result, err
		}
		f.review = &contracts.DeliveryReviewInput{BaseRevision: c.BaseRevision, CandidateRevision: c.Candidate,
			Tree: snapshot.Manifest.Tree, File: contracts.CheckFixturePath,
			BlobSHA256:     contracts.SHA256([]byte("def clamp_percent(value):\n    return max(0, min(100, value))\n")),
			ProposalSHA256: digest, VerificationSHA256: c.Predecessor, ObservedSHA256: digest,
			Bundle: contracts.Artifact{RelativePath: filepath.ToSlash(path), SHA256: snapshot.Manifest.BundleSHA256, Size: snapshot.Manifest.BundleBytes}}
		result.Review = f.review
		result.EvidenceSHA256, _ = contracts.Digest(f.review)
		return result, nil
	case contracts.DeliveryHandoff:
		if f.review == nil {
			return result, fmt.Errorf("handoff lacks a reviewed fixture snapshot")
		}
		result.Review, result.Artifact, result.EvidenceSHA256 = f.review, &f.review.Bundle, c.Predecessor
		return result, nil
	default:
		return result, fmt.Errorf("unexpected synthetic delivery stage %s", c.Stage)
	}
}
