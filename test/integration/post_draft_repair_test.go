//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

func TestColdDraftRepairRestore(t *testing.T) {
	t.Run("supervised", func(t *testing.T) { exerciseDraftRepairRestore(t, false) })
	t.Run("delegated", func(t *testing.T) { exerciseDraftRepairRestore(t, true) })
}

func exerciseDraftRepairRestore(t *testing.T, delegated bool) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 110*time.Second)
	defer stop()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSpace(string(command(t, ".", "git", "rev-parse", "--show-toplevel")))
	binary := filepath.Join(work, "factory")
	command(t, repo, "go", "build", "-o", binary, "./cmd/factory")
	daemon := coldDraftFixtureDaemon(t, repo, work)
	installRoot := filepath.Join(work, "installation")
	if err := os.Mkdir(installRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	installation := decode[control.Installation](t, command(t, work, binary, "install", "--root", installRoot, "--factoryd", daemon))
	ports := chooseTemporalFixturePorts(t)
	addr := net.JoinHostPort("127.0.0.1", ports.grpc)
	startServer := func() *process {
		return startTemporal(t, ctx, repo, filepath.Join(work, "temporal"), ports)
	}
	server := startServer()
	temporal := dial(t, ctx, addr)
	command(t, work, "temporal", "--disable-config-env", "--disable-config-file", "--address", addr,
		"operator", "namespace", "update", "--namespace", namespace, "--retention", contracts.MinRetention.String())

	root := filepath.Join(work, "candidates")
	const base = "def clamp_percent(value):\n    return value\n"
	const behavior = "Clamp the percentage to the specified range."
	const rule = "Cap values above 100 at 100."
	instructions := behavior + "\n" + rule + "\n"
	instructions += strings.Repeat("x", contracts.MaxPublicTaskInstructions-len(instructions))
	const taskFile = "docs/trials/percent.py"
	check := contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: taskFile,
		Cases: []contracts.PythonCLICase{{Stdin: "101\n", ExpectedStdout: "100\n"}}}
	checkDigest, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: taskFile,
		Instructions: instructions, PreimageSHA256: contracts.SHA256([]byte(base)), CheckSHA256: checkDigest}
	cfg := control.ClampDeliveryConfig{SchemaVersion: contracts.Version, CandidateRoot: root, Task: &task}
	cfg.Native.PublicTaskGateway = true
	cfg.Native.NativeProfileSHA256 = lima.PublicTaskNativeProfileSHA256()
	cfg.Verifier.PythonCheck = &check
	taskDigest, err := contracts.Digest(task)
	if err != nil {
		t.Fatal(err)
	}
	const correction = "Use the reviewed upper bound on the outside of the clamp expression."
	var key ed25519.PrivateKey
	target := prepareRestoreDeliveryWith(t, work, installation.Factory, ports.grpc, false, taskFile, func(e *contracts.Enrollment, manifest *contracts.Manifest) {
		if delegated {
			pub, private, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			key = private
			digest, err := contracts.Digest(*manifest)
			if err != nil {
				t.Fatal(err)
			}
			cfg.RepairGrant = contracts.DraftRepairGrant{
				Version: 1, ManifestSHA256: digest, Repository: contracts.PublicGitHubRepository{ID: 50, Owner: "fixture", Name: "example"},
				Issue: 66, CriteriaSHA256: contracts.SHA256([]byte("exact criteria")), SettingsRevision: contracts.SHA256([]byte("settings")),
				CorrectionSHA256: contracts.SHA256([]byte(correction)), Check: contracts.ReviewCheck{Name: "check", AppID: 15368}, Attempts: 2,
				Service: contracts.LocalReviewAuthority{Principal: "repair-service", PublicKey: base64.StdEncoding.EncodeToString(pub)}}
			e.Delivery.RepairGrant = cfg.RepairGrant
		}
		cfg.SourceEnrollment = *e
		cfg.SourceEnrollment.Delivery = nil
		cfg.SourceEnrollment.TaskQueue = contracts.ExpectedTaskQueue(e.EvidenceRoot)
		cfgDigest, err := contracts.Digest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.Delivery.File, e.Delivery.TaskSHA256, e.Delivery.ConfigSHA256 = task.File, taskDigest, cfgDigest
		e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	})
	e := read[contracts.Enrollment](t, target.Enrollment)
	r := read[contracts.EnrollmentReceipt](t, target.Receipt)
	m := read[contracts.Manifest](t, target.Manifest)
	socketRoot, err := os.MkdirTemp("", "cold-repair-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketRoot)
	socketRoot, err = filepath.EvalSymlinks(socketRoot)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(socketRoot, "o")
	config := filepath.Join(work, "delivery.json")
	write(t, config, cfg)
	startOwner := func() *process {
		t.Helper()
		p := start(t, ctx, work, installation.FactoryD, "--enrollment", target.Enrollment, "--delivery-config", config,
			"--operator-socket", socket, "--operator-receipt", target.Receipt)
		until(t, ctx, 10*time.Second, "installed fixture owner socket", func() bool {
			info, err := os.Lstat(socket)
			return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0o600
		})
		return p
	}
	wait := func(run contracts.RunRef, state string) contracts.Admission {
		t.Helper()
		var a contracts.Admission
		until(t, ctx, 20*time.Second, "owner socket status "+state, func() bool {
			var err error
			a, err = operator.Call(ctx, socket, operator.Request{
				SchemaVersion: contracts.Version, Operation: operator.Status, RunID: run.RunID, Manifest: m,
			})
			return err == nil && a.Run == run && a.State == state
		})
		return a
	}
	review := func(a contracts.Admission, decisionID, action string) error {
		t.Helper()
		receipt := a.Delivery.Receipt
		_, err := operator.Call(ctx, socket, operator.Request{SchemaVersion: contracts.Version, Operation: action, RunID: a.Run.RunID, Manifest: m,
			Review: &contracts.OperatorReview{Findings: restoreReviewFindings, Decision: contracts.DeliveryDecision{
				ID: decisionID, Action: action, Run: a.Run, RequestSHA256: a.RequestDigest, Candidate: receipt.Candidate,
				EvidenceSHA256: receipt.EvidenceSHA256, FindingsSHA256: contracts.SHA256([]byte(restoreReviewFindings)),
			}}})
		return err
	}
	owner := startOwner()
	criteriaPath := filepath.Join(work, "criteria.json")
	criteria := control.TaskCriteria{SchemaVersion: contracts.Version, Scope: e.Scope, TaskID: m.TaskID, SourceURI: m.SourceURI,
		BaseRevision: m.BaseRevision, File: task.File, Route: "synthetic-public-file-responses", CheckSHA256: checkDigest, Behavior: behavior,
		Boundaries: []control.BoundaryCriterion{{Rule: rule, Case: 1}}}
	inspect := func(input control.TaskCriteria) control.DeliveryPreRun {
		t.Helper()
		write(t, criteriaPath, input)
		return decode[control.DeliveryPreRun](t, command(t, work, installation.Factory, "delivery", "pre-run",
			"--manifest", target.Manifest, "--enrollment", target.Enrollment, "--delivery-config", config, "--criteria", criteriaPath))
	}
	missing, staleCriteria := criteria, criteria
	missing.Boundaries = nil
	staleCriteria.BaseRevision = "older"
	probes := []struct {
		input control.TaskCriteria
		gap   string
	}{
		{missing, "boundary_rules"},
		{missing, "boundary_rules"},
		{staleCriteria, "base_revision"},
	}
	gaps := make(map[string]int)
	for _, probe := range probes {
		held := inspect(probe.input)
		if held.State != "criteria_hold" || held.Criteria == nil || held.Criteria.InputsSHA256 != "" ||
			!reflect.DeepEqual(held.Criteria.Gaps, []string{probe.gap}) {
			t.Fatalf("expected only %s and no reviewed input digest", probe.gap)
		}
		gaps[held.Criteria.Gaps[0]]++
	}
	t.Logf("Before submission: %d distinct gaps, %d repeated, counts %v", len(gaps), len(probes)-len(gaps), gaps)
	preview := inspect(criteria)
	if preview.Criteria == nil || len(preview.Criteria.Gaps) != 0 || !contracts.IsDigest(preview.Criteria.InputsSHA256) {
		t.Fatal("corrected checklist did not yield gap-free reviewed inputs")
	}
	submit := []string{"submit", "--enrollment", target.Enrollment, "--receipt", target.Receipt, "--manifest", target.Manifest,
		"--delivery-config", config, "--criteria", criteriaPath, "--reviewed-inputs-sha256", preview.Criteria.InputsSHA256}
	changedManifest, changedChecklist := m, criteria
	changedManifest.SourceURI = "https://github.com/example/project/issues/56"
	changedChecklist.SourceURI = changedManifest.SourceURI
	write(t, target.Manifest, changedManifest)
	if delegated {
		write(t, criteriaPath, changedChecklist)
		reject(t, work, contracts.CodeConflict, installation.Factory, "delivery", "pre-run", "--manifest", target.Manifest, "--enrollment", target.Enrollment, "--delivery-config", config, "--criteria", criteriaPath)
	} else {
		alternate := inspect(changedChecklist)
		if alternate.Criteria == nil || len(alternate.Criteria.Gaps) != 0 || !contracts.IsDigest(alternate.Criteria.InputsSHA256) || alternate.Criteria.InputsSHA256 == preview.Criteria.InputsSHA256 {
			t.Fatal("new reference not independently reviewable")
		}
	}
	reject(t, work, contracts.CodeConflict, installation.Factory, submit...)
	t.Log("changed tracker and matching checklist rejected with original reviewed digest")
	write(t, target.Manifest, m)
	write(t, criteriaPath, staleCriteria)
	reject(t, work, contracts.CodeConflict, installation.Factory, submit...)
	admissions, err := temporal.QueryWorkflow(ctx, r.WorkflowID, r.RunID, workflows.AdmissionListQuery, "")
	if err != nil {
		t.Fatal(err)
	}
	var beforeSubmit workflows.AdmissionListResult
	if err := admissions.Get(&beforeSubmit); err != nil || len(beforeSubmit.Items) != 0 || beforeSubmit.NextAfter != "" {
		t.Fatalf("expected no admissions after stale submission, got %+v, error %v", beforeSubmit, err)
	}
	write(t, criteriaPath, criteria)
	a := decode[contracts.Admission](t, command(t, work, installation.Factory, submit...))
	again := decode[contracts.Admission](t, command(t, work, installation.Factory, submit...))
	if a.Run.RunID == "" || a.Run != again.Run {
		t.Fatal("checked retry did not recover the admitted run")
	}
	if err := review(wait(a.Run, "WAITING_DECISION"), "approve-original", contracts.DeliveryApprove); err != nil {
		t.Fatal(err)
	}
	original := wait(a.Run, "SUCCEEDED")
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	checkDraftRepairPromptRefusal(t, ctx, temporal, socket, r, e, m, original)
	now := time.Now().UTC()
	input := *original.Delivery.Receipt.Review
	repair := contracts.DraftRepair{SchemaVersion: contracts.Version, OwnerUID: uint32(os.Geteuid()), OriginalRun: original.Run,
		OriginalRequestSHA256: original.RequestDigest, HandoffEvidenceSHA256: original.Artifact.SHA256,
		OriginalReview: input, Correction: correction,
		AuthorizedAt: now, Deadline: now.Add(time.Minute),
		Feedback: contracts.DraftRepairFeedback{RepositoryID: "50", PullRequestID: "80", PullRequestNumber: "2",
			EvidenceID: "92", Kind: contracts.DraftRepairCheckFailure, HeadRevision: input.CandidateRevision,
			BaseRevision: input.BaseRevision, PublicationSHA256: contracts.SHA256([]byte("synthetic draft approval")),
			EvidenceSHA256: contracts.SHA256([]byte("synthetic attributed failure"))}}
	// Start at the controller's retention and Temporal update boundary. The normal
	// owner review/status socket and all cold restore validators are exercised.
	// GitHub observation and model/verifier execution are test doubles here.
	store := evidence.Store{Root: e.EvidenceRoot}
	reserve := func(d contracts.DraftRepair) (contracts.DraftRepair, error) {
		if delegated {
			return store.RecordServiceDraftRepair(ctx, e, m, original, d)
		}
		return store.RecordDraftRepair(ctx, original, uint32(os.Geteuid()), d)
	}
	if delegated {
		pull := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 80, PullNumber: 2, Base: input.BaseRevision, Head: input.CandidateRevision}
		publication := repair.Feedback.PublicationSHA256
		unsigned, prepareErr := contracts.PrepareServiceRepair(e, m, original, pull, publication, repair.Feedback, correction, now)
		if prepareErr != nil {
			t.Fatal(prepareErr)
		}
		if unsigned.ValidateInput(e, m, original.RequestDigest) == nil || unsigned.Service.Signature != "" {
			t.Fatal("unsigned repair admitted")
		}
		nearEnd, err := contracts.PrepareServiceRepair(e, m, original, pull, publication, repair.Feedback, correction, e.ExpiresAt.Add(-time.Second))
		if err != nil || nearEnd.Deadline != e.ExpiresAt {
			t.Fatal("repair window did not end at enrollment expiry", err)
		}
		for _, change := range []string{"epoch", "submission", "pull", "number", "head", "publication", "correction", "failure", "handoff", "scope", "expired"} {
			a, p, f, text, at := original, pull, repair.Feedback, correction, now
			switch change {
			case "epoch":
				a.EpochID = "other"
			case "submission":
				a.SubmissionID = "other"
			case "pull":
				p.PullID++
			case "number":
				p.PullNumber++
			case "head":
				p.Head = contracts.SHA256([]byte("other"))
			case "publication":
				f.PublicationSHA256 = contracts.SHA256([]byte("other"))
			case "correction":
				text += " extra"
			case "failure":
				f.EvidenceID = ""
			case "handoff":
				a.State = "FAILED"
			case "scope":
				a.Scope.ProjectID = "another"
			case "expired":
				at = e.ExpiresAt
			}
			if got, err := contracts.PrepareServiceRepair(e, m, a, p, publication, f, text, at); err == nil || got != (contracts.DraftRepair{}) {
				t.Fatalf("prepared mismatched repair: %s", change)
			}
		}
		checkSigningRecovery(t, e, m, original, pull, unsigned, key)
		repair, err = store.RequestServiceDraftRepair(ctx, e, m, original, pull, unsigned, time.Now, func(_ context.Context, d contracts.DraftRepair) (string, error) {
			if d != unsigned {
				return "", errors.New("different decision")
			}
			payload, err := d.ServiceSigningBytes(e)
			if err != nil {
				return "", err
			}
			return base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload)), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordDraftRepair(ctx, original, 0, repair); err == nil {
			t.Fatal("service decision accepted by owner path")
		}
	}
	retained, err := reserve(repair)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(id string, value contracts.DraftRepair, readReply bool) (contracts.Admission, error) {
		req := contracts.DraftRepairRequest{Manifest: m, Repair: value}
		handle, err := temporal.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{UpdateID: id, WorkflowID: r.WorkflowID,
			RunID: r.RunID, UpdateName: workflows.DraftRepairUpdate, WaitForStage: client.WorkflowUpdateStageCompleted, Args: []any{req}})
		var got contracts.Admission
		if err != nil || !readReply {
			return got, err
		}
		err = handle.Get(ctx, &got)
		return got, err
	}
	concurrent := repair
	if !delegated {
		concurrent.Deadline = repair.Deadline.Add(time.Second)
	}
	if delegated {
		// Simulate losing the process after the first durable reservation.
		// Recover with the new unsigned observation, without signing again.
		fresh, err := contracts.PrepareServiceRepair(e, m, original, contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 80, PullNumber: 2, Base: input.BaseRevision, Head: input.CandidateRevision}, repair.Feedback.PublicationSHA256, repair.Feedback, correction, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		restored := evidence.Store{Root: e.EvidenceRoot}
		recovered, err := restored.ResumeServiceDraftRepair(ctx, e, m, original, fresh, time.Now().UTC())
		if err != nil || recovered != retained {
			t.Fatalf("failed to recover original signed decision: %v", err)
		}
		concurrent = recovered
	} else {
		concurrent, err = reserve(concurrent)
	}
	if err != nil || !reflect.DeepEqual(concurrent, retained) {
		t.Fatalf("concurrent authority did not retain the first exact approval: %+v %v", concurrent, err)
	}
	discarded := make(chan error, 1)
	go func() { _, err := issue("initial-update", retained, false); discarded <- err }()
	successor, err := issue("concurrent-update", concurrent, true)
	if err != nil || <-discarded != nil || successor.Run == original.Run || successor.DraftRepair == nil ||
		!successor.DraftRepair.SameDecision(repair) {
		t.Fatalf("duplicate update did not preserve an exact single successor: %+v %v", successor, err)
	}
	pending := wait(successor.Run, contracts.DeliveryWaitingPlan)
	if pending.Delivery.Call.Candidate != input.CandidateRevision || pending.Delivery.Call.Attempt != 2 || buildStarts(t, history(t, ctx, temporal, successor.Run)) != 0 {
		t.Fatalf("successor did not wait for a fresh plan against its original candidate: %+v", pending)
	}
	page, err := operator.List(ctx, socket, "")
	wantOriginal := contracts.OperatorHandoffRef{Run: original.Run, ArtifactSHA256: original.Artifact.SHA256}
	if err != nil || len(page.Items) != 1 || page.Items[0].Run != successor.Run || page.Items[0].OriginalHandoff == nil ||
		*page.Items[0].OriginalHandoff != wantOriginal {
		t.Fatalf("owner work page did not retain the verified original handoff identity: %+v, %v", page, err)
	}
	raw, err := json.Marshal(page)
	if err != nil || strings.Contains(string(raw), repair.Correction) {
		t.Fatal("owner work page included the private draft correction")
	}
	prior, err := operator.CallExport(ctx, socket, operator.Request{SchemaVersion: contracts.Version,
		Operation: operator.Export, RunID: wantOriginal.Run.RunID, Manifest: m})
	if err != nil || prior.Run != wantOriginal.Run || prior.EvidenceSHA256 != wantOriginal.ArtifactSHA256 ||
		prior.OriginalRun != nil || prior.Delivery == nil || prior.Delivery.CandidateRevision != input.CandidateRevision {
		t.Fatalf("original handoff could not be verified during corrective work: %+v, %v", prior, err)
	}
	owner.stop(t, syscall.SIGTERM)
	temporal.Close()
	server.stop(t, syscall.SIGTERM)
	server = startServer()
	temporal = dial(t, ctx, addr)
	owner = startOwner()
	expected := wait(successor.Run, contracts.DeliveryWaitingPlan)
	retry, err := issue("retry-after-restart", retained, true)
	if err != nil || retry.Run != successor.Run || !reflect.DeepEqual(retry.DraftRepair, expected.DraftRepair) {
		t.Fatalf("lost response after restart created or changed the successor: %+v %v", retry, err)
	}
	if again := wait(original.Run, "SUCCEEDED"); !reflect.DeepEqual(original, again) {
		t.Fatal("original handoff changed when the successor resumed")
	}
	putDeliveryFixtureFile(t, filepath.Join(root, "repair-plan-ready"), []byte("fixture accepted the exact repair plan"))
	pending = wait(successor.Run, "WAITING_DECISION")
	// Restart while the decision itself is pending. The earlier restart
	// exercises recovery of a plan, before there is an owner decision.
	before := pendingConsoleDecision(t, ctx, installation.Factory, socket, pending)
	owner.stop(t, syscall.SIGTERM)
	temporal.Close()
	server.stop(t, syscall.SIGTERM)
	server = startServer()
	temporal = dial(t, ctx, addr)
	owner = startOwner()
	if restored := wait(successor.Run, "WAITING_DECISION"); !reflect.DeepEqual(restored, pending) {
		t.Fatal("pending corrective admission changed during restart")
	}
	if restored := pendingConsoleDecision(t, ctx, installation.Factory, socket, pending); !reflect.DeepEqual(restored, before) {
		t.Fatal("restart changed the pending console decision")
	}
	stale := pending
	stage := *pending.Delivery
	stale.Delivery = &stage
	receipt := *stage.Receipt
	stage.Receipt = &receipt
	receipt.EvidenceSHA256 = original.Delivery.Receipt.EvidenceSHA256
	if receipt.EvidenceSHA256 == pending.Delivery.Receipt.EvidenceSHA256 {
		t.Fatal("fixture requires distinct original and successor evidence")
	}
	var refusal *contracts.Error
	if err := review(stale, "stale-evidence", contracts.DeliveryApprove); !errors.As(err, &refusal) || refusal.Code != contracts.CodeConflict {
		t.Fatalf("expected a conflict for original evidence on the successor, got %v", err)
	}
	if after := pendingConsoleDecision(t, ctx, installation.Factory, socket, pending); !reflect.DeepEqual(after, before) {
		t.Fatal("stale feedback changed the pending console decision")
	}

	type reviewSummary struct {
		Decision          string `json:"decision"`
		CandidateRevision string `json:"candidate_revision"`
		UnifiedDiff       string `json:"unified_diff"`
		UnifiedDiffSHA256 string `json:"unified_diff_sha256"`
		OwnerAction       string `json:"-"`
		RepairEvidence    string `json:"-"`
		VerifierEvidence  string `json:"-"`
	}
	readSummary := func() reviewSummary {
		t.Helper()
		type summaryView struct {
			reviewSummary
			Checks []struct {
				Name, Status string
				OwnerAction  string `json:"owner_action"`
				Digest       string `json:"evidence_sha256"`
			}
		}
		view := decode[summaryView](t, command(t, work, installation.Factory, "operator", "review-summary", "--socket", socket,
			"--manifest", target.Manifest, "--run-id", successor.Run.RunID, "--include-source"))
		for _, check := range view.Checks {
			if check.OwnerAction != "" {
				if view.OwnerAction != "" || check.Name != "Owner decision" || check.Status != "passed" || !contracts.IsDigest(check.Digest) {
					t.Fatal("unexpected owner action in repair report")
				}
				view.OwnerAction = check.OwnerAction
			}
			switch check.Name {
			case "Draft repair evidence":
				view.RepairEvidence = check.Status
			case "Retained verifier evidence":
				view.VerifierEvidence = check.Status
			}
		}
		return view.reviewSummary
	}
	pendingSummary := readSummary()
	legacySource := decode[map[string]json.RawMessage](t, command(t, work, installation.Factory, "operator", "review-source",
		"--socket", socket, "--manifest", target.Manifest, "--run-id", successor.Run.RunID,
		"--evidence-sha256", pending.Delivery.Receipt.EvidenceSHA256))
	if _, found := legacySource["repair_evidence_ready"]; found || len(legacySource["after"]) == 0 {
		t.Fatal("the pre-existing source response changed instead of opting in via review-summary")
	}
	// This cold-history fixture substitutes the verifier runner and does not
	// retain worker receipts. Its review diff and separate repair proof still exist.
	if pendingSummary.OwnerAction != "" || pendingSummary.Decision != "hold" || pendingSummary.RepairEvidence != "passed" ||
		pendingSummary.VerifierEvidence != "unconfirmed" || pendingSummary.CandidateRevision != pending.Delivery.Receipt.Candidate ||
		pendingSummary.UnifiedDiff == "" || pendingSummary.UnifiedDiffSHA256 != contracts.SHA256([]byte(pendingSummary.UnifiedDiff)) {
		t.Fatal("open repaired-candidate review did not bind the displayed change to the exact child")
	}
	decisions, err := filepath.Glob(filepath.Join(e.EvidenceRoot, "*", "draft-repair-*", "evidence.json"))
	if err != nil || len(decisions) != 1 {
		t.Fatalf("expected one retained correction decision: %v", err)
	}
	originalArtifact := filepath.Join(e.EvidenceRoot, filepath.FromSlash(original.Artifact.RelativePath))
	approvalSHA, err := contracts.Digest(*original.Delivery.Call.Decision)
	if err != nil {
		t.Fatal(err)
	}
	approval := filepath.Join(filepath.Dir(filepath.Dir(originalArtifact)), "review-"+approvalSHA, "evidence.json")
	for _, missing := range []struct{ name, path string }{
		{"original bundle", filepath.Join(root, filepath.FromSlash(input.Bundle.RelativePath))},
		{"original approval", approval},
		{"original handoff evidence", originalArtifact},
		{"correction decision", decisions[0]},
	} {
		t.Run("pending summary with missing "+missing.name, func(t *testing.T) {
			temporarilyAbsent(t, missing.path, func() {
				blocked := readSummary()
				if blocked.Decision != "hold" || blocked.RepairEvidence != "unconfirmed" ||
					blocked.CandidateRevision != pendingSummary.CandidateRevision ||
					blocked.UnifiedDiffSHA256 != pendingSummary.UnifiedDiffSHA256 {
					t.Fatal("missing repair evidence should hold owner review and preserve the verified successor diff")
				}
			})
		})
	}
	if recovered := readSummary(); recovered != pendingSummary {
		t.Fatal("restoring the repair evidence did not restore owner review readiness")
	}
	if err := review(pending, "forbidden-third-build", contracts.DeliveryRepair); err == nil {
		t.Fatal("owner could authorize a third build")
	}
	if err := review(pending, "approve-successor", contracts.DeliveryApprove); err != nil {
		t.Fatal(err)
	}
	revised := wait(successor.Run, "SUCCEEDED")
	doneSummary := readSummary()
	if doneSummary.OwnerAction != "approve_handoff" || doneSummary.Decision != "local_handoff_recorded" || doneSummary.CandidateRevision != pendingSummary.CandidateRevision ||
		doneSummary.UnifiedDiff != pendingSummary.UnifiedDiff || doneSummary.UnifiedDiffSHA256 != pendingSummary.UnifiedDiffSHA256 {
		t.Fatal("retained review replaced the exact repaired-candidate change")
	}
	for _, b := range []struct {
		name   string
		bundle contracts.Artifact
	}{
		{"original", input.Bundle}, {"successor", revised.Delivery.Receipt.Review.Bundle},
	} {
		t.Run("review summary pins "+b.name+" bundle", func(t *testing.T) {
			bundlePath := filepath.Join(root, filepath.FromSlash(b.bundle.RelativePath))
			manifest := filepath.Join(filepath.Dir(bundlePath), "manifest.json")
			saved, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(saved), b.bundle.SHA256, contracts.SHA256([]byte("changed local pin")), 1)
			if changed == string(saved) {
				t.Fatal("snapshot manifest did not contain the bundle digest")
			}
			putDeliveryFixtureFile(t, manifest, []byte(changed))
			defer putDeliveryFixtureFile(t, manifest, saved)
			out, err := invoke(ctx, work, installation.Factory, "operator", "review-summary", "--socket", socket,
				"--manifest", target.Manifest, "--run-id", revised.Run.RunID, "--include-source")
			if err == nil || !strings.Contains(string(out), `"code":"conflict"`) || strings.Contains(string(out), `"unified_diff"`) {
				t.Fatalf("retained diff bypassed the independently approved pin: %v: %s", err, out)
			}
		})
	}
	if restored := readSummary(); restored != doneSummary {
		t.Fatal("restoring the exact bundle pins changed the retained-handoff review summary")
	}
	redactedRaw := command(t, work, installation.Factory, "operator", "export", "--socket", socket,
		"--manifest", target.Manifest, "--run-id", revised.Run.RunID)
	redacted := decode[contracts.EvidenceExport](t, redactedRaw)
	if !redacted.CheckFor(m, revised.Run.RunID) || redacted.OriginalRun == nil ||
		*redacted.OriginalRun != original.Run || redacted.Delivery.ParentRevision != input.CandidateRevision ||
		strings.Contains(string(redactedRaw), repair.Correction) {
		t.Fatalf("redacted export lost exact lineage or disclosed the correction: %s", redactedRaw)
	}
	originalCheckpoint, revisedCheckpoint := filepath.Join(work, "original.json"), filepath.Join(work, "revised.json")
	write(t, originalCheckpoint, original)
	write(t, revisedCheckpoint, revised)

	owner.stop(t, syscall.SIGTERM)
	temporal.Close()
	server.stop(t, syscall.SIGTERM)
	startServer()
	cold := dial(t, ctx, addr)
	defer cold.Close()
	admissionHistory := history(t, ctx, cold, parent)
	originalHistory := history(t, ctx, cold, original.Run)
	revisedHistory := history(t, ctx, cold, revised.Run)
	if count(admissionHistory, enumspb.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED) != 2 ||
		count(admissionHistory, enumspb.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED) != 2 ||
		buildStarts(t, originalHistory) != 1 || buildStarts(t, revisedHistory) != 1 {
		t.Fatal("admission or server restart did not preserve exactly one original and one successor build")
	}
	// Preserve the original supervised capture path for rollback comparisons.
	capture := "TestColdDraftRepairRestore"
	if delegated {
		capture = "TestColdDelegatedRepairRestore"
	}
	if output := os.Getenv(deliveryReplayCapture); output != "" {
		if err := os.Mkdir(filepath.Join(output, capture), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct {
		name   string
		events *historypb.History
	}{
		{"admission-after-draft-repair", admissionHistory},
		{"original-delivery", originalHistory},
		{"successor-delivery", revisedHistory},
	} {
		verifyDeliveryReplay(t, item.events)
		captureDeliveryReplayIn(t, capture, item.name, item.events)
	}
	restore := func(checkpoint string) []string {
		return []string{"restore-check", "--enrollment", target.Enrollment, "--receipt", target.Receipt,
			"--manifest", target.Manifest, "--checkpoint", checkpoint, "--candidate-root", root}
	}
	for _, want := range []struct {
		path      string
		admission contracts.Admission
	}{{originalCheckpoint, original}, {revisedCheckpoint, revised}} {
		got := decode[contracts.Admission](t, command(t, work, installation.Factory, restore(want.path)...))
		if !reflect.DeepEqual(got, want.admission) {
			t.Fatalf("cold restore differed for %v", want.admission.Run)
		}
	}
	parentBlob := filepath.Join(root, filepath.FromSlash(input.Bundle.RelativePath))
	successorBlob := filepath.Join(root, filepath.FromSlash(revised.Delivery.Receipt.Review.Bundle.RelativePath))
	t.Run("publication restores both bundles without PATH lookup", func(t *testing.T) {
		now := time.Now().UTC()
		intentPath, approvalPath := filepath.Join(work, "repair-intent.json"), filepath.Join(work, "repair-approval.json")
		write(t, intentPath, github.DraftIntent{SchemaVersion: contracts.Version, AppBotID: 22,
			Marker: contracts.SHA256([]byte("trusted Git test")), RepairParentSHA: input.CandidateRevision,
			Target: github.Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: r.EnrollmentDigest,
				Owner: "fixture", Repository: "sample", RepositoryID: 51, BaseBranch: "main", BaseSHA: e.BaseRevision,
				HeadRepositoryID: 51, HeadBranch: "factory-fixture/restored-repair", HeadSHA: revised.Delivery.Call.Candidate,
				CheckName: "Factory fixture draft", CheckAppID: 15368, Deadline: now.Add(time.Minute)}})
		digest := func(path string) string {
			t.Helper()
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return contracts.SHA256(data)
		}
		write(t, approvalPath, control.PublicationApproval{SchemaVersion: contracts.Version, Effect: "push",
			InstallationID: r.InstallationID, NamespaceID: r.NamespaceID, EnrollmentRun: parent, Run: revised.Run,
			HandoffEvidenceSHA256: revised.Artifact.SHA256, IntentSHA256: digest(intentPath),
			AppInstallation: github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 1, InstallationID: 2, AccountID: 3},
			ApprovedAt:      now.Add(-time.Minute), ExpiresAt: now.Add(2 * time.Minute),
			EffectiveActionsReviewed: true, NoPublisherBypass: true, ExclusiveRefCustody: true})
		args := append(restore(revisedCheckpoint), "--intent", intentPath, "--approval", approvalPath, "--approval-sha256", digest(approvalPath))
		args[0] = "branch-create"
		t.Setenv("PATH", t.TempDir())
		const signingRequired = "supply --app-jwt-stdin for an unreserved publication attempt"
		// Signing is deliberately absent. The CLI can reach that guard only
		// after restoring both bundles and checking exact publication authority.
		if out, err := invoke(ctx, work, installation.Factory, args...); err == nil || !strings.Contains(string(out), signingRequired) {
			t.Fatalf("verified repaired handoff did not reach the signing guard: %v: %s", err, out)
		}
		temporarilyAbsent(t, parentBlob, func() {
			if out, err := invoke(ctx, work, installation.Factory, args...); err == nil || strings.Contains(string(out), signingRequired) {
				t.Fatalf("repaired handoff reached publication without the original bundle: %v: %s", err, out)
			}
		})
		for _, bundle := range []struct {
			name, path string
		}{{"original", parentBlob}, {"successor", successorBlob}} {
			t.Run(bundle.name+" bundle digest checked before parsing", func(t *testing.T) {
				raw, err := os.ReadFile(bundle.path)
				if err != nil || len(raw) == 0 {
					t.Fatalf("read retained bundle: %v", err)
				}
				putDeliveryFixtureFile(t, bundle.path, []byte(strings.Repeat("x", len(raw))))
				defer putDeliveryFixtureFile(t, bundle.path, raw)
				out, err := invoke(ctx, work, installation.Factory, args...)
				if err == nil || !strings.Contains(string(out), "Git bundle differs from its reviewed SHA-256") {
					t.Fatalf("damaged bundle was not rejected before restoring Git objects: %v: %s", err, out)
				}
			})
			t.Run(bundle.name+" bundle digest comes from the approved handoff", func(t *testing.T) {
				bundleSHA256 := digest(bundle.path)
				manifest := filepath.Join(filepath.Dir(bundle.path), "manifest.json")
				saved, err := os.ReadFile(manifest)
				if err != nil {
					t.Fatal(err)
				}
				newDigest := contracts.SHA256([]byte("mismatched snapshot record"))
				changed := strings.Replace(string(saved), bundleSHA256, newDigest, 1)
				if changed == string(saved) {
					t.Fatal("the local snapshot manifest did not contain the retained bundle digest")
				}
				putDeliveryFixtureFile(t, manifest, []byte(changed))
				defer putDeliveryFixtureFile(t, manifest, saved)
				out, err := invoke(ctx, work, installation.Factory, args...)
				if err == nil || !strings.Contains(string(out), "stored snapshot manifest differs from the expected bundle digest") {
					t.Fatalf("local manifest superseded the pin in the approved handoff: %v: %s", err, out)
				}
			})
		}
	})
	temporarilyAbsent(t, parentBlob, func() {
		if out, err := invoke(ctx, work, installation.Factory, restore(revisedCheckpoint)...); err == nil {
			t.Fatalf("missing original bundle did not fence successor restore: %s", out)
		}
	})
	temporarilyAbsent(t, decisions[0], func() {
		reject(t, work, contracts.CodeEvidenceLost, installation.Factory, restore(revisedCheckpoint)...)
	})
	decisionBytes, err := os.ReadFile(decisions[0])
	if err != nil {
		t.Fatal(err)
	}
	if delegated {
		changed := strings.Replace(string(decisionBytes), repair.Service.Signature, base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)), 1)
		if changed == string(decisionBytes) {
			t.Fatal("missing service signature in retained decision")
		}
		putDeliveryFixtureFile(t, decisions[0], []byte(changed))
		reject(t, work, contracts.CodeEvidenceLost, installation.Factory, restore(revisedCheckpoint)...)
		putDeliveryFixtureFile(t, decisions[0], decisionBytes)
	}
	changed := strings.Replace(string(decisionBytes), repair.Correction, "Changed correction after reservation.", 1)
	if changed == string(decisionBytes) {
		t.Fatal("fixture could not change the retained correction")
	}
	putDeliveryFixtureFile(t, decisions[0], []byte(changed))
	reject(t, work, contracts.CodeEvidenceLost, installation.Factory, restore(revisedCheckpoint)...)
	putDeliveryFixtureFile(t, decisions[0], decisionBytes)
	bare := filepath.Join(work, "independent.git")
	command(t, work, "git", "init", "--quiet", "--bare", "--object-format=sha256", bare)
	command(t, bare, "git", "bundle", "unbundle", successorBlob)
	revision := revised.Delivery.Receipt.Review.CandidateRevision
	commitParents := strings.TrimSpace(string(command(t, bare, "git", "rev-list", "--parents", "-n", "1", revision)))
	if commitParents != revision+" "+input.CandidateRevision {
		t.Fatal("restored candidate lacks the original draft as its sole parent")
	}
	if got := strings.TrimSpace(string(command(t, target.Repository, "git", "rev-parse", "HEAD"))); got != e.BaseRevision {
		t.Fatal("draft repair changed the enrolled source repository")
	}
	if !admissionHistory.Equal(history(t, ctx, cold, parent)) || !originalHistory.Equal(history(t, ctx, cold, original.Run)) ||
		!revisedHistory.Equal(history(t, ctx, cold, revised.Run)) {
		t.Fatal("cold restore changed recorded workflow history")
	}
	t.Logf("restored both exact Git bundles and child histories from the same admission: %s and %s", original.Run.RunID, revised.Run.RunID)
}

func checkDraftRepairPromptRefusal(t *testing.T, ctx context.Context, temporal client.Client, socket string,
	r contracts.EnrollmentReceipt, e contracts.Enrollment, m contracts.Manifest, original contracts.Admission) {
	t.Helper()
	now := time.Now().UTC()
	marshal := func(value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	intent := marshal(github.DraftIntent{SchemaVersion: contracts.Version, AppBotID: 22, Marker: contracts.SHA256([]byte("unused synthetic marker")),
		Target: github.Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: r.EnrollmentDigest,
			Owner: "fixture", Repository: "sample", RepositoryID: 50, BaseBranch: "main", BaseSHA: e.BaseRevision,
			HeadRepositoryID: 50, HeadBranch: "factory-fixture/sample", HeadSHA: original.Delivery.Call.Candidate,
			CheckName: "Factory fixture draft", CheckAppID: 15368, Deadline: now.Add(time.Minute)}})
	approval := marshal(control.PublicationApproval{SchemaVersion: contracts.Version, Effect: "draft",
		InstallationID: r.InstallationID, NamespaceID: r.NamespaceID, EnrollmentRun: parent, Run: original.Run,
		HandoffEvidenceSHA256: original.Artifact.SHA256, IntentSHA256: contracts.SHA256(intent),
		AppInstallation: github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 1, InstallationID: 2, AccountID: 3},
		ApprovedAt:      now.Add(-time.Minute), ExpiresAt: now.Add(2 * time.Minute),
		EffectiveActionsReviewed: true, NoPublisherBypass: true, ExclusiveRefCustody: true})
	request := operator.Request{SchemaVersion: contracts.Version, Operation: operator.RepairDraft,
		RunID: original.Run.RunID, Manifest: m, DraftRepair: &contracts.OperatorDraftRepair{
			Proposal: contracts.DraftRepairProposal{SchemaVersion: contracts.Version, HandoffEvidenceSHA256: original.Artifact.SHA256,
				PullRequestID: 80, PullRequestNumber: 2, FeedbackKind: contracts.DraftRepairChangesRequested, FeedbackID: 92,
				Correction: strings.Repeat("x", contracts.MaxMessage)},
			PublicationIntent: intent, PublicationApproval: approval, PublicationSHA256: contracts.SHA256(approval),
		}}
	var refused *contracts.Error
	if _, err := operator.Call(ctx, socket, request); !errors.As(err, &refused) || refused.Code != contracts.CodeInvalid ||
		strings.Contains(refused.Message, "Shorten the correction") {
		t.Fatalf("fresh unpinned review repair was not refused before preparing its prompt: %v", err)
	}
	request.DraftRepair.Proposal.ReviewBodySHA256 = contracts.SHA256([]byte("Review the oversized correction."))
	_, err := operator.Call(ctx, socket, request)
	if !errors.As(err, &refused) || refused.Code != contracts.CodeInvalid ||
		!strings.Contains(refused.Message, "Shorten the correction to at most") || !strings.Contains(refused.Message, "UTF-8 bytes") {
		t.Fatalf("oversized repair prompt did not return the owner's correction limit: %v", err)
	}
	if got := count(history(t, ctx, temporal, parent), enumspb.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED); got != 1 {
		t.Fatalf("oversized prompt started a repair child: found %d children", got)
	}
	records, err := filepath.Glob(filepath.Join(e.EvidenceRoot, "*", "draft-repair-*"))
	if err != nil || len(records) != 0 {
		t.Fatalf("oversized prompt retained an owner correction or reservation: %v (%v)", records, err)
	}
}

func temporarilyAbsent(t *testing.T, path string, check func()) {
	t.Helper()
	if err := os.Rename(path, path+".held"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Rename(path+".held", path); err != nil {
			t.Error(err)
		}
	}()
	check()
}

// coldDraftFixtureDaemon substitutes only the runner for this test. The
// installed daemon still verifies enrollment, owns the socket and authenticates
// decisions through the same production entry point.
func coldDraftFixtureDaemon(t *testing.T, repo, work string) string {
	t.Helper()
	source := filepath.Join(repo, "cmd", "factoryd", "main.go")
	stock, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	const entry = "return c.ServeClampDelivery(ctx, delivery)"
	if strings.Count(string(stock), entry) != 1 {
		t.Fatal("unexpected installed delivery runner declaration")
	}
	injected := strings.Replace(string(stock), entry,
		"return c.ServeDelivery(ctx, e.Delivery.ConfigSHA256, &coldDraftRepairActivities{enrollment: e, root: delivery.CandidateRoot})", 1)
	staged := filepath.Join(work, "fixture-daemon.go")
	putDeliveryFixtureFile(t, staged, []byte(injected))
	overlay := filepath.Join(work, "overlay.json")
	write(t, overlay, map[string]map[string]string{"Replace": {
		source: staged,
		filepath.Join(repo, "cmd", "factoryd", "cold_draft_fixture.go"): filepath.Join(repo, "test", "integration", "testdata", "cold_draft_repair_fixture.go"),
	}})
	output := filepath.Join(work, "factoryd")
	command(t, repo, "go", "build", "-overlay", overlay, "-o", output, "./cmd/factoryd")
	return output
}

func buildStarts(t *testing.T, history *historypb.History) int {
	t.Helper()
	started := 0
	var firstCheck time.Time
	var checkedCall string
	for _, event := range history.Events {
		a := event.GetActivityTaskScheduledEventAttributes()
		if a == nil || a.ActivityType.GetName() != workflows.DeliveryActivity {
			continue
		}
		var step contracts.DeliveryStep
		if err := converter.GetDefaultDataConverter().FromPayloads(a.Input, &step); err != nil {
			t.Fatal(err)
		}
		if step.Call.Stage != contracts.DeliveryBuild {
			continue
		}
		switch step.Action {
		case contracts.DeliveryCheckPlan:
			if firstCheck.IsZero() {
				firstCheck = event.EventTime.AsTime()
				var err error
				checkedCall, err = contracts.Digest(step.Call)
				if err != nil {
					t.Fatal(err)
				}
			}
		case contracts.DeliveryStart:
			// The synthetic runner uses the call digest as its approved plan.
			digest, err := contracts.Digest(step.Call)
			when := event.EventTime.AsTime()
			if err != nil || firstCheck.IsZero() || when.Before(firstCheck) || digest != checkedCall || step.PlanSHA256 != checkedCall {
				t.Fatal("build start did not follow the first plan check for this exact call")
			}
			t.Logf("Attempt %d: first scheduled plan check to scheduled build start %s", step.Call.Attempt, when.Sub(firstCheck))
			started++
		}
	}
	return started
}

type consoleDecision struct {
	EnrollmentID string `json:"enrollment_id"`
	Scope        contracts.Scope
	Runs         []contracts.OperatorWork
	Error        string
}

func pendingConsoleDecision(t *testing.T, ctx context.Context, factory, socket string, pending contracts.Admission) consoleDecision {
	t.Helper()
	link, token, stop := startOperatorConsole(t, ctx, factory, "--socket", socket)
	defer stop()
	link.Path = "/api/work"
	client := &http.Client{Transport: &http.Transport{}, Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	get := func(authenticated bool) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if authenticated {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	denied := get(false)
	denied.Body.Close()
	if denied.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated queue returned %d", denied.StatusCode)
	}
	res := get(true)
	defer res.Body.Close()
	var view struct{ Sources []consoleDecision }
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&view) != nil || len(view.Sources) != 1 {
		t.Fatal("expected one console source")
	}
	source := view.Sources[0]
	if source.Error != "" || source.EnrollmentID == "" || source.Scope != pending.Scope || len(source.Runs) != 1 {
		t.Fatal("console did not retain a single enrolled decision")
	}
	item := source.Runs[0]
	receipt := pending.Delivery.Receipt
	if item.State != "waiting-for-review" || item.Run != pending.Run || item.RequestSHA256 != pending.RequestDigest ||
		item.CandidateRevision != receipt.Candidate || item.EvidenceSHA256 != receipt.EvidenceSHA256 ||
		item.Deadline == nil || item.OriginalHandoff == nil || item.Reason == "" ||
		!reflect.DeepEqual(item.PermittedNextActions, []string{"approve", "cancel"}) {
		t.Fatalf("wrong pending correction identity or actions: %s %v", item.State, item.PermittedNextActions)
	}
	return source
}
