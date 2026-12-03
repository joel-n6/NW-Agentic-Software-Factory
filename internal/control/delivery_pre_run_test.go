package control

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

func TestDeliveryPreRunDoesNotGrantLaunchOrPublication(t *testing.T) {
	target := testRepositories(t).Repositories[0]
	source, err := LoadEnrollment(target.Enrollment)
	if err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(target.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	native := lima.WorkerConfig{SchemaVersion: contracts.Version, StateRoot: dir("journal"), LimaPath: filepath.Join(root, "no-executable"),
		LimaHome: dir("native"), Instance: "native", ReviewedGateway: true, NativeProfileSHA256: lima.ReviewedNativeProfileSHA256()}
	verifier := native
	verifier.LimaHome, verifier.Instance = dir("verifier"), "verifier"
	verifier.ReviewedGateway, verifier.NativeProfileSHA256 = false, ""
	limits := worker.CapacityLimits{SchemaVersion: contracts.Version, Host: 2,
		Projects: []worker.ProjectCapacity{{ProjectID: source.Scope.ProjectID, Limit: 2}}}
	pin, err := contracts.Digest(limits)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.EnrollCapacity(t.Context(), native.StateRoot, limits); err != nil {
		t.Fatal(err)
	}
	journal, err := worker.JournalID(native.StateRoot)
	if err != nil {
		t.Fatal(err)
	}
	native.CapacitySHA256, verifier.CapacitySHA256 = pin, pin
	cfg := ClampDeliveryConfig{SchemaVersion: contracts.Version, SourceEnrollment: source, CandidateRoot: dir("candidates"),
		PlansRoot: dir("plans"), Native: native, Verifier: verifier,
		NativeTarget:   contracts.WorkerTarget{RunnerID: "native", BootID: "fixture", JournalID: journal, CapacitySHA256: pin},
		VerifierTarget: contracts.WorkerTarget{RunnerID: "verifier", BootID: "fixture", JournalID: journal, CapacitySHA256: pin}}
	e, err := BindClampDelivery(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.DeliverCandidate, m.DelaySeconds = true, 0
	out, err := InspectDeliveryPreRun(t.Context(), e, cfg, m, nil, nil, nil)
	if err != nil || out.Scope != e.Scope || out.BaseRevision != e.BaseRevision || out.Run != nil ||
		out.State != "admission_not_observed" || out.Builder.Model != contracts.CodexSmokeModel ||
		out.Builder.Source != "enrolled_profile" || out.Builder.HarnessVersion != contracts.CodexSmokeVersion ||
		out.Spend.Authorization != "not_inspected" || out.Spend.Balance != "not_inspected" || out.Spend.OneCallCeiling != nil ||
		out.AllowedEffects.SourceWrite != "denied" || out.AllowedEffects.GitHubWrite != "separate_publication_approval" ||
		out.RequiredChecks[0].SHA256 != lima.CandidateCheckSHA256() {
		t.Fatalf("inaccurate pre-run view: %+v %v", out, err)
	}
	issued := time.Now().UTC()
	requestSHA, _ := contracts.Digest(m)
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "existing"}
	call := contracts.DeliveryCall{Scope: e.Scope, Run: run, RequestSHA256: requestSHA,
		ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision,
		Stage: contracts.DeliveryBuild, Attempt: 1, IssuedAt: issued, Deadline: issued.Add(time.Minute)}
	status := contracts.Admission{Scope: e.Scope, Run: run, EpochID: e.EpochID, TaskID: m.TaskID,
		SubmissionID: m.SubmissionID, RequestDigest: requestSHA, State: "RUNNING",
		Delivery: &contracts.DeliveryProgress{State: "RUNNING", Call: call}}
	out, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &status, nil, nil)
	if err != nil || out.Run == nil || *out.Run != run || out.LaunchDeadline == nil || out.NextDecision != "inspect_current_owner_status" {
		t.Fatalf("running launch was presented as preapproved or absent: %+v %v", out, err)
	}
	if files, err := os.ReadDir(cfg.PlansRoot); err != nil || len(files) != 0 {
		t.Fatalf("pre-run wrote a native plan: %v, %v", files, err)
	}
	changed := cfg
	changed.Native.Instance = "substitution"
	_, err = InspectDeliveryPreRun(t.Context(), e, changed, m, nil, nil, nil)
	expectCode(t, err, contracts.CodeConflict)
	foreign := status
	foreign.Scope.RepositoryID = "foreign"
	_, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &foreign, nil, nil)
	expectCode(t, err, contracts.CodeConflict)
	_, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &status, nil, &spend.PendingEnrollment{})
	expectCode(t, err, contracts.CodeConflict)
}

func TestPreRunPreparationRequiresExactPublicLaunchWithoutGrant(t *testing.T) {
	now := time.Now().UTC()
	hash := contracts.SHA256([]byte("reviewed inputs"))
	const source = "print(17)\n"
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "minutes.py", Instructions: "Round up.",
		PreimageSHA256: contracts.SHA256([]byte(source)), CheckSHA256: hash}
	taskSHA, _ := contracts.Digest(task)
	call := contracts.DeliveryCall{Scope: contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "public"},
		Run: contracts.RunRef{WorkflowID: "workflow", RunID: "child"}, ConfigSHA256: hash, RequestSHA256: hash,
		BaseRevision: "base", Stage: contracts.DeliveryBuild, Attempt: 1, File: task.File, TaskSHA256: taskSHA,
		IssuedAt: now, Deadline: now.Add(time.Minute)}
	ref := deliveryLaunch(call, "builder")
	native := clampNative{task: &task, config: lima.WorkerConfig{NativeProfileSHA256: lima.PublicTaskNativeProfileSHA256()},
		target: contracts.WorkerTarget{RunnerID: "native", BootID: "fixture"}}
	prepared := DeliveryPlanPreparation{Call: call, Request: contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex,
		IssuedAt: call.IssuedAt, Deadline: call.Deadline, RunnerID: native.target.RunnerID, BootID: native.target.BootID,
		OutputLimit: 32768, ProfileSHA256: native.config.NativeProfileSHA256, PolicySHA256: policy.Digest(),
		Prepared:   &contracts.PreparedProfile{ManifestSHA256: hash, SubjectRevision: "synthetic-base", ConfigSHA256: hash},
		PublicTask: &contracts.PublicTaskInput{Task: task, Preimage: source},
	}}
	if got, err := validatePreRunPreparation(native, call, ref, prepared); err != nil || got.Ref != ref || got.NativeModel() != contracts.CodexSmokeModel {
		t.Fatalf("could not inspect the prepared request before grant: %+v %v", got, err)
	}
	for name, substitute := range map[string]func(*DeliveryPlanPreparation){
		"grant already written": func(v *DeliveryPlanPreparation) { v.PlanWritten = true },
		"wrong builder":         func(v *DeliveryPlanPreparation) { v.Request.Ref.Run.RunID = "foreign" },
		"changed stage":         func(v *DeliveryPlanPreparation) { v.Call.Deadline = v.Call.Deadline.Add(time.Second) },
		"changed preimage": func(v *DeliveryPlanPreparation) {
			input := *v.Request.PublicTask
			input.Preimage = "print(18)\n"
			v.Request.PublicTask = &input
		},
		"changed model": func(v *DeliveryPlanPreparation) {
			input := *v.Request.PublicTask
			input.Model = contracts.PublicTaskLunaModel
			v.Request.PublicTask = &input
		},
	} {
		t.Run(name, func(t *testing.T) {
			other := prepared
			substitute(&other)
			_, err := validatePreRunPreparation(native, call, ref, other)
			expectCode(t, err, contracts.CodeConflict)
		})
	}
}

func TestDeliveryPreRunSpendCeilingIsBoundToTheRequest(t *testing.T) {
	now := time.Now().UTC()
	req := contracts.LaunchRequest{
		Ref: contracts.LaunchRef{Scope: contracts.Scope{ProjectID: "test", RepositoryID: "repo", SourceID: "task"},
			Run: contracts.RunRef{WorkflowID: "workflow", RunID: "child"}, StepID: "builder", AttemptID: "one", LaunchID: "clamp"},
		Kind: contracts.KindReviewedCodex, Deadline: now.Add(time.Minute),
	}
	digest, _ := contracts.Digest(req)
	cfg := ClampDeliveryConfig{Native: lima.WorkerConfig{StateRoot: "/fixture/journal"},
		NativeTarget: contracts.WorkerTarget{JournalID: contracts.SHA256([]byte("journal"))}}
	base := PreRunSpend{State: "quote_unavailable", Balance: "not_inspected", Authorization: "not_inspected"}
	quote := spend.PendingEnrollment{Quote: &spend.ReviewedQuote{},
		Worker: worker.DispatchBinding{StateRoot: cfg.Native.StateRoot, JournalSHA256: cfg.NativeTarget.JournalID, RequestSHA256: digest},
		Terms: spend.Grant{Launch: req.Ref, Model: req.NativeModel(), WorstCaseMicroUSD: 100,
			NotBefore: now.Add(-time.Minute), ExpiresAt: req.Deadline}}
	out, err := preRunSpend(base, quote, cfg, req, now)
	if err != nil || out.State != "reviewed_one_call_quote" || out.OneCallCeiling == nil || *out.OneCallCeiling != 100 ||
		out.Balance != "not_inspected" || out.Authorization != "not_inspected" {
		t.Fatalf("ceiling was lost or treated as balance or authority: %+v %v", out, err)
	}
	out, err = preRunSpend(base, quote, cfg, req, now.Add(2*time.Minute))
	if err != nil || out.State != "quote_outside_window" || out.OneCallCeiling != nil {
		t.Fatalf("published an expired amount as current: %+v %v", out, err)
	}
	for name, substitute := range map[string]func(*spend.PendingEnrollment){
		"model":   func(v *spend.PendingEnrollment) { v.Terms.Model = contracts.PublicTaskLunaModel },
		"run":     func(v *spend.PendingEnrollment) { v.Terms.Launch.Run.RunID = "other" },
		"request": func(v *spend.PendingEnrollment) { v.Worker.RequestSHA256 = contracts.SHA256([]byte("different")) },
		"journal": func(v *spend.PendingEnrollment) { v.Worker.StateRoot += "-other" },
		"window":  func(v *spend.PendingEnrollment) { v.Terms.ExpiresAt = req.Deadline.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := quote
			substitute(&bad)
			_, err := preRunSpend(base, bad, cfg, req, now)
			expectCode(t, err, contracts.CodeConflict)
		})
	}
}
