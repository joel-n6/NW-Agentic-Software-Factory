package control

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const (
	testSolPreparedConfigSHA256 = "bb8a557585b2141402fcbd51b00b27644c2ed38c2224e19aa3141fbd69a86435"
	testPreparedSubject         = "1bce7fdb35185a5454b6f4a83fd168768298213c7bec66e0773ffa957268e37d"
)

func TestDeliveryPreRunDoesNotGrantLaunchOrPublication(t *testing.T) {
	source, m, root := clampTestTask(t)
	source.Delivery = nil
	source.TaskQueue = contracts.ExpectedTaskQueue(source.EvidenceRoot)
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
		out.DispatchReadiness != "not_inspected" ||
		out.AllowedEffects.SourceWrite != "denied" || out.AllowedEffects.GitHubWrite != "separate_publication_approval" ||
		out.RequiredChecks[0].SHA256 != lima.CandidateCheckSHA256() {
		t.Fatalf("inaccurate pre-run view: %+v %v", out, err)
	}
	if len(out.RequiredChecks) != 3 {
		t.Fatalf("unexpected required checks: %+v", out.RequiredChecks)
	}
	clarification := m
	clarification.RequireClarification = true
	out, err = InspectDeliveryPreRun(t.Context(), e, cfg, clarification, nil, nil, nil)
	if err != nil || len(out.RequiredChecks) != 4 || out.RequiredChecks[2].Name != "Owner clarification on the exact candidate" {
		t.Fatalf("mandatory clarification missing from preview: %+v %v", out, err)
	}
	issued := time.Now().UTC()
	requestSHA, _ := contracts.Digest(m)
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"}
	call := contracts.DeliveryCall{Scope: e.Scope, Run: run, RequestSHA256: requestSHA,
		ConfigSHA256: e.Delivery.ConfigSHA256, BaseRevision: e.BaseRevision,
		Stage: contracts.DeliveryBuild, Attempt: 1, IssuedAt: issued, Deadline: issued.Add(time.Minute)}
	status := contracts.Admission{Scope: e.Scope, Run: run, EpochID: e.EpochID, TaskID: m.TaskID,
		SubmissionID: m.SubmissionID, RequestDigest: requestSHA, State: "RUNNING",
		Delivery: &contracts.DeliveryProgress{State: "RUNNING", Call: call}}
	noProgress := status
	noProgress.Delivery, noProgress.State = nil, "FAILED"
	noProgress.DraftRepair = &contracts.DraftRepair{OriginalRun: status.Run}
	noProgress.Run = contracts.RunRef{WorkflowID: contracts.DraftRepairWorkflowID(status.Run), RunID: "12345678-1234-4234-8234-123456789abc"}
	out, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &noProgress, nil, nil)
	if err != nil || out.Run == nil || *out.Run != noProgress.Run || out.State != noProgress.State ||
		out.Builder.Model != "unconfirmed" || out.Builder.Route != "unconfirmed" || out.Builder.ProfileSHA256 != "" ||
		len(out.RequiredChecks) != 0 || out.AllowedEffects.CandidateFile != "" || out.AllowedEffects.CandidateWrite != "unconfirmed" {
		t.Fatalf("no-progress run was attributed to a locally supplied builder: %+v %v", out, err)
	}
	failLoad := func() (PreRunInputs, error) {
		return PreRunInputs{}, errors.New("unavailable launch artifacts")
	}
	out, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &status, nil, failLoad)
	if err != nil || out.Run == nil || *out.Run != run || out.LaunchDeadline == nil ||
		out.NextDecision != "inspect_dispatch_state_before_any_new_approval" || out.Spend.State != "running_request_unconfirmed" ||
		out.Spend.OneCallCeiling != nil || out.Builder.RequestSHA256 != "" {
		t.Fatalf("running launch was presented as preapproved or absent: %+v %v", out, err)
	}
	if files, err := os.ReadDir(cfg.PlansRoot); err != nil || len(files) != 0 {
		t.Fatalf("pre-run wrote a native plan: %v, %v", files, err)
	}
	t.Run("current public task grant advice rechecks recorded state and plan", func(t *testing.T) {
		public := cfg
		public.Native.ReviewedGateway, public.Native.PublicTaskGateway = false, true
		public.Native.NativeProfileSHA256 = lima.PublicTaskNativeProfileSHA256()
		check := contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: contracts.CheckFixturePath,
			Cases: []contracts.PythonCLICase{{Stdin: "1\n", ExpectedStdout: "1\n"}}}
		checkSHA, err := check.Digest()
		if err != nil {
			t.Fatal(err)
		}
		public.Task = &contracts.PublicFileTask{SchemaVersion: contracts.Version, File: check.File,
			Instructions: "Clamp the percentage.", PreimageSHA256: contracts.SHA256([]byte(clampBase)), CheckSHA256: checkSHA}
		public.Verifier.PythonCheck = &check
		t.Run("criteria", func(t *testing.T) { checkCriteria(t, source, public, m) })
		t.Run("repair checklist", func(t *testing.T) { checkRepairTrialCriteria(t, public) })
		bound, err := BindClampDelivery(source, public)
		if err != nil {
			t.Fatal(err)
		}
		inconsistent := bound
		other := *bound.Delivery
		other.FundedPublicTask = true
		inconsistent.Delivery = &other
		inconsistent.TaskQueue = contracts.ExpectedDeliveryTaskQueue(bound.EvidenceRoot, bound.Scope, other)
		_, err = InspectDeliveryPreRun(t.Context(), inconsistent, public, m, nil, nil, nil)
		expectCode(t, err, contracts.CodeConflict)
		active := call
		active.ConfigSHA256, active.TaskSHA256, active.File = bound.Delivery.ConfigSHA256, bound.Delivery.TaskSHA256, check.File
		running := status
		running.Delivery = &contracts.DeliveryProgress{State: running.State, Call: active}
		got, err := InspectDeliveryPreRun(t.Context(), bound, public, m, &running, nil, failLoad)
		if err != nil || got.State != "RUNNING" || got.Builder.RequestSHA256 != "" || got.Spend.State != "running_request_unconfirmed" ||
			got.Spend.OneCallCeiling != nil {
			t.Fatalf("running status or unconfirmed spend was lost after removing its plan: %+v %v", got, err)
		}
		waiting := running
		waiting.State = contracts.DeliveryWaitingPlan
		waiting.Delivery = &contracts.DeliveryProgress{State: waiting.State, Call: active}
		future := waiting
		futureCall := active
		futureCall.IssuedAt = time.Now().UTC().Add(5 * time.Second)
		future.Delivery = &contracts.DeliveryProgress{State: future.State, Call: futureCall}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &future, nil, failLoad)
		if err != nil || got.State != future.State || got.LaunchDeadline != nil || got.Spend.OneCallCeiling != nil ||
			got.NextDecision != "inspect_current_owner_status" {
			t.Fatalf("future-issued stage supplied launch advice: %+v %v", got, err)
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, nil)
		if err != nil || got.NextDecision != "review_exact_launch_plan" {
			t.Fatalf("could not inspect an active public-file builder: %+v %v", got, err)
		}
		moved := public.PlansRoot + ".moved"
		if err := os.Rename(public.PlansRoot, moved); err != nil {
			t.Fatal(err)
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, nil)
		if err != nil || got.Builder.StoredGrant != "unconfirmed" || got.NextDecision != "inspect_private_plan" {
			t.Fatalf("missing plan directory was interpreted as a known absence of a plan: %+v %v", got, err)
		}
		if err := os.Symlink(moved, public.PlansRoot); err != nil {
			t.Fatal(err)
		}
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, nil)
		expectCode(t, err, contracts.CodeInvalid)
		if err := os.Remove(public.PlansRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(moved, public.PlansRoot); err != nil {
			t.Fatal(err)
		}
		ref := deliveryLaunch(active, "builder")
		inScope := spend.PendingEnrollment{Terms: spend.Grant{Launch: ref, Model: contracts.CodexSmokeModel, ExpiresAt: active.Deadline},
			Worker: worker.DispatchBinding{StateRoot: public.Native.StateRoot, JournalSHA256: public.NativeTarget.JournalID}}
		inScopeQuote := func() (PreRunInputs, error) { return PreRunInputs{Spend: &inScope}, nil }
		wrongLaunch := inScope
		wrongLaunch.Terms.Launch.Run.RunID = "foreign-child"
		foreignQuote := func() (PreRunInputs, error) { return PreRunInputs{Spend: &wrongLaunch}, nil }
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, foreignQuote)
		expectCode(t, err, contracts.CodeConflict)
		wrongTask := inScope
		wrongTask.PublicTask = &spend.PublicTaskProjection{Binding: contracts.PublicTaskBinding{
			TaskSHA256: contracts.SHA256([]byte("different task")),
		}}
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, func() (PreRunInputs, error) {
			return PreRunInputs{Spend: &wrongTask}, nil
		})
		expectCode(t, err, contracts.CodeConflict)
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, inScopeQuote)
		if err != nil || got.State != contracts.DeliveryWaitingPlan || got.NextDecision != "review_exact_launch_plan" ||
			got.Spend.State != "quote_unavailable" || got.Spend.OneCallCeiling != nil {
			t.Fatalf("quote without a comparable request hid recorded status or advertised a ceiling: %+v %v", got, err)
		}
		missing := func() (PreRunInputs, error) {
			return PreRunInputs{PreparationUnavailable: true}, nil
		}
		missingQuote := func() (PreRunInputs, error) {
			return PreRunInputs{}, nil
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, missing)
		if err != nil || got.State != contracts.DeliveryWaitingPlan || got.Builder.RequestEvidence != "unconfirmed" ||
			got.NextDecision != "inspect_saved_launch_request" || got.Spend.OneCallCeiling != nil {
			t.Fatalf("missing inputs hid the recorded state or supplied grant advice: %+v %v", got, err)
		}
		if _, err := InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, failLoad); err == nil {
			t.Fatal("preview accepted a present but invalid optional input")
		}
		readCancelled := func(context.Context) (contracts.Admission, error) {
			cancelled := waiting
			cancelled.State = "CANCEL_REQUESTED"
			return cancelled, nil
		}
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, readCancelled, nil)
		expectCode(t, err, contracts.CodeConflict)
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, readCancelled, missing)
		expectCode(t, err, contracts.CodeConflict)

		pin := contracts.SHA256([]byte("test profile"))
		request := contracts.LaunchRequest{SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex,
			RunnerID: public.NativeTarget.RunnerID, BootID: public.NativeTarget.BootID,
			ProfileSHA256: public.Native.NativeProfileSHA256, PolicySHA256: policy.Digest(), OutputLimit: publicTaskOutputLimit,
			IssuedAt: active.IssuedAt, Deadline: active.Deadline,
			Prepared:   &contracts.PreparedProfile{ManifestSHA256: pin, SubjectRevision: testPreparedSubject, ConfigSHA256: testSolPreparedConfigSHA256},
			PublicTask: &contracts.PublicTaskInput{Task: *public.Task, Preimage: clampBase}}
		plan := ClampNativePlan{SchemaVersion: contracts.Version, Call: active, Request: request,
			Input: launchpolicy.PreparedInputs{Config: filepath.Join(root, "missing-profile.json"),
				ContextRequest: filepath.Join(root, "context.json"), ProfileRoot: dir("profile-output"),
				SubjectBundle: filepath.Join(root, "subject.bundle")},
			PromptSHA256: contracts.SHA256([]byte(request.PublicTask.Prompt())), BaseSHA256: public.Task.PreimageSHA256}
		data, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		key, _ := contracts.Digest(ref)
		planPath := filepath.Join(public.PlansRoot, key+".json")
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, func(context.Context) (contracts.Admission, error) {
			return waiting, os.WriteFile(planPath, data, 0o600)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "native plan changed") {
			t.Fatalf("installed plan did not invalidate the waiting preview: %v", err)
		}
		recipeSHA := public.Native.Runner().ExpectedNativeRecipeSHA256()
		facts := testPreRunFacts(t, request, recipeSHA)
		plan.Grant = policy.Grant{SchemaVersion: policy.Version, GrantID: "grant", Binding: facts.Binding, Effect: facts.Effect,
			NotBefore: active.IssuedAt.Add(-time.Minute), ExpiresAt: active.IssuedAt, MaxOutputBytes: request.OutputLimit}
		data, err = json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = (clampNative{config: public.Native, target: public.NativeTarget, plans: public.PlansRoot, task: public.Task}).
			CheckPlan(t.Context(), active, ref)
		expectCode(t, err, contracts.CodeConflict)
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, nil)
		if err != nil || got.State != contracts.DeliveryWaitingPlan || got.Builder.StoredGrant != "not_current_for_request" ||
			got.NextDecision != "review_stored_launch_grant" || got.Spend.State != "quote_unavailable" {
			t.Fatalf("expired plan grant was not described separately from spend: %+v %v", got, err)
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, missingQuote)
		if err != nil || got.Builder.RequestEvidence != "matches_admitted_stage" || got.Builder.StoredGrant != "not_current_for_request" ||
			got.NextDecision != "review_stored_launch_grant" || got.Spend.OneCallCeiling != nil {
			t.Fatalf("missing quote hid the expired stored grant: %+v %v", got, err)
		}
		plan.Grant.ExpiresAt = active.Deadline.Add(-time.Second)
		if plan.hasCurrentGrant(active.IssuedAt, recipeSHA) {
			t.Fatal("grant ending before the launch deadline was treated as current")
		}
		plan.Grant.ExpiresAt = call.Deadline
		data, err = json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, missingQuote)
		if err != nil || got.Builder.StoredGrant != "current_for_request" || got.Spend.State != "quote_unavailable" ||
			got.NextDecision == "review_stored_launch_grant" {
			t.Fatalf("missing quote changed the current stored grant: %+v %v", got, err)
		}
		wrongBoot := plan
		wrongBoot.Grant.Binding.BootID = "other-boot"
		if wrongBoot.hasCurrentGrant(active.IssuedAt, recipeSHA) {
			t.Fatal("a contradictory boot identity was described as current")
		}
		t.Run("a seal withdrawn during status readback cannot supply an amount", func(t *testing.T) {
			seals, err := filepath.EvalSymlinks(dir("readback-seals"))
			if err != nil {
				t.Fatal(err)
			}
			route, tls := filepath.Join(seals, "route"), filepath.Join(seals, "tls")
			const sealed = "synthetic route test input"
			for _, path := range []string{route, tls} {
				if err := os.WriteFile(path, []byte(sealed), 0o400); err != nil {
					t.Fatal(err)
				}
			}
			projection, err := spend.ReviewPublicTask(*request.PublicTask)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := contracts.Digest(request)
			if err != nil {
				t.Fatal(err)
			}
			sealSHA := contracts.SHA256([]byte(sealed))
			price := inScope
			price.Worker.RequestSHA256 = digest
			price.Terms.NotBefore, price.Terms.WorstCaseMicroUSD = active.IssuedAt, 3
			price.PublicTask = &projection
			price.Quote = &spend.ReviewedQuote{ProjectedRequestSHA256: projection.RequestSHA256,
				HostRouteSHA256: sealSHA, TLSPeerPolicySHA256: sealSHA, ExpiresAt: price.Terms.ExpiresAt}
			price.ReviewedFiles = &spend.ReviewedRouteFiles{Route: route, TLSPeerPolicy: tls}
			withPrice := func() (PreRunInputs, error) { return PreRunInputs{Spend: &price}, nil }
			before, err := InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, withPrice)
			if err != nil || before.Spend.OneCallCeiling == nil || *before.Spend.OneCallCeiling != 3 {
				t.Fatalf("fixture has no sealed quote: %+v %v", before, err)
			}
			after, err := InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, func(context.Context) (contracts.Admission, error) {
				return waiting, os.Remove(tls)
			}, withPrice)
			if err != nil || after.Builder != before.Builder || after.Spend.State != "quote_unavailable" ||
				after.Spend.OneCallCeiling != nil {
				t.Fatalf("withdrawing a seal changed independent evidence or kept the old amount: %+v %v", after, err)
			}
		})
		if os.Geteuid() != 0 {
			if err := os.Chmod(planPath, 0); err != nil {
				t.Fatal(err)
			}
			got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, func(context.Context) (contracts.Admission, error) {
				return waiting, nil
			}, nil)
			if err != nil || got.State != contracts.DeliveryWaitingPlan || got.Builder.RequestEvidence != "unconfirmed" ||
				got.Builder.StoredGrant != "unconfirmed" || got.Builder.RequestSHA256 != "" || got.Spend.OneCallCeiling != nil {
				t.Fatalf("unreadable stored plan hid state or implied a grant: %+v %v", got, err)
			}
			saved := DeliveryPlanPreparation{Call: active, Request: request, Input: plan.Input, Facts: facts}
			different := plan
			binding := *different.Request.Prepared
			binding.ManifestSHA256 = contracts.SHA256([]byte("other setup"))
			different.Request.Prepared = &binding
			updated, err := json.Marshal(different)
			if err != nil {
				t.Fatal(err)
			}
			_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, func(context.Context) (contracts.Admission, error) {
				if err := os.Chmod(planPath, 0o600); err != nil {
					return waiting, err
				}
				return waiting, os.WriteFile(planPath, updated, 0o600)
			}, func() (PreRunInputs, error) { return PreRunInputs{Preparation: &saved}, nil })
			if err == nil || !strings.Contains(err.Error(), "differs from the latest stored plan") {
				t.Fatalf("a later-readable conflicting plan was not reported: %v", err)
			}
			expectCode(t, err, contracts.CodeConflict)
			if err := os.Chmod(planPath, 0); err != nil {
				t.Fatal(err)
			}
			_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, func(context.Context) (contracts.Admission, error) {
				return waiting, os.Chmod(planPath, 0o600)
			}, nil)
			if err == nil || !strings.Contains(err.Error(), "became readable") {
				t.Fatalf("plan becoming readable did not demand a fresh preview: %v", err)
			}
			expectCode(t, err, contracts.CodeConflict)
		}
		if err := os.Remove(planPath); err != nil {
			t.Fatal(err)
		}
		offline := public.Native.StateRoot + ".offline"
		if err := os.Rename(public.Native.StateRoot, offline); err != nil {
			t.Fatal(err)
		}
		got, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, inScopeQuote)
		if err != nil || got.State != contracts.DeliveryWaitingPlan || got.Builder.RequestEvidence != "not_observed" ||
			got.NextDecision != "review_exact_launch_plan" || got.Spend.OneCallCeiling != nil || got.DispatchReadiness != "not_inspected" {
			t.Fatalf("metadata preview depended on the live journal or implied readiness: %+v %v", got, err)
		}
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, nil, foreignQuote)
		expectCode(t, err, contracts.CodeConflict)
		_, err = InspectDeliveryPreRun(t.Context(), bound, public, m, &waiting, readCancelled, inScopeQuote)
		expectCode(t, err, contracts.CodeConflict)
		if err := os.Rename(offline, public.Native.StateRoot); err != nil {
			t.Fatal(err)
		}
	})
	changed := cfg
	changed.Native.Instance = "substitution"
	_, err = InspectDeliveryPreRun(t.Context(), e, changed, m, nil, nil, nil)
	expectCode(t, err, contracts.CodeConflict)
	foreign := status
	foreign.Scope.RepositoryID = "foreign"
	_, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &foreign, nil, nil)
	expectCode(t, err, contracts.CodeConflict)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = InspectDeliveryPreRun(cancelled, e, cfg, m, nil, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("preview ignored cancellation: %v", err)
	}

	// An existing child remains readable after its submission epoch ends.
	source.IssuedAt, source.ExpiresAt = issued.Add(-2*time.Minute), issued.Add(-time.Minute)
	cfg.SourceEnrollment = source
	e, err = BindClampDelivery(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.IssuedAt = source.IssuedAt
	call.IssuedAt, call.Deadline = m.IssuedAt, source.ExpiresAt
	call.ConfigSHA256 = e.Delivery.ConfigSHA256
	call.RequestSHA256, _ = contracts.Digest(m)
	status.RequestDigest, status.Delivery.Call = call.RequestSHA256, call
	_, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, nil, nil, nil)
	expectCode(t, err, contracts.CodeExpired)
	if err := os.Rename(cfg.Native.StateRoot, cfg.Native.StateRoot+".offline"); err != nil {
		t.Fatal(err)
	}
	out, err = InspectDeliveryPreRun(t.Context(), e, cfg, m, &status, nil, failLoad)
	if err != nil || out.Run == nil || *out.Run != run || out.LaunchDeadline != nil ||
		out.Spend.OneCallCeiling != nil || out.NextDecision != "inspect_current_owner_status" {
		t.Fatalf("historical child was hidden or presented as a live launch: %+v %v", out, err)
	}
}

func TestLoadDeliveryPreparationAcceptsLargeIndentedOutput(t *testing.T) {
	preparation := DeliveryPlanPreparation{Request: contracts.LaunchRequest{PublicTask: &contracts.PublicTaskInput{
		Preimage: strings.Repeat("&", 8192), Repair: &contracts.PublicTaskRepair{Prior: strings.Repeat("<", 8192)},
	}}}
	data, err := json.MarshalIndent(preparation, "", "  ")
	if err != nil || len(data) <= jsoninput.MaxBytes {
		t.Fatalf("fixture failed to exceed the private plan limit: %d bytes: %v", len(data), err)
	}
	path := filepath.Join(t.TempDir(), "prepare-attempt.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDeliveryPreparation(path)
	if err != nil || got.Request.PublicTask.Preimage != preparation.Request.PublicTask.Preimage ||
		got.Request.PublicTask.Repair.Prior != preparation.Request.PublicTask.Repair.Prior {
		t.Fatalf("large preparation output did not round trip: %v", err)
	}
	rawPath := filepath.Dir(path) + "/not-present/../" + filepath.Base(path)
	if _, err := LoadDeliveryPreparation(rawPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a non-openable supplied path selected a different record: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDeliveryPreparation(path); !DeliveryInputUnavailable(err) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("unreadable prepared file was not distinguished: %v", err)
		}
	}
}

func TestLoadDeliveryPreparationRejectsNonregularRecords(t *testing.T) {
	dir, err := os.MkdirTemp("", "prep-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "input")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	_, err = LoadDeliveryPreparation(socket)
	expectCode(t, err, contracts.CodeInvalid)
	if DeliveryInputUnavailable(err) {
		t.Fatal("a nonregular preparation was reported as unreadable")
	}
}

func TestDeliveryPreRunStopsAdvisingAtEitherDeadline(t *testing.T) {
	now := time.Now().UTC()
	later := now.Add(time.Minute)
	for _, tc := range []struct {
		enrollment, launch time.Time
	}{{now, later}, {later, now}} {
		out := DeliveryPreRun{LaunchDeadline: &tc.launch, NextDecision: "inspect_saved_launch_request",
			Builder: PreRunBuilder{Source: "prepared_request", RequestEvidence: "not_observed"}}
		if out.launchWindowCurrent(now, tc.enrollment, contracts.DeliveryCall{IssuedAt: now.Add(-time.Minute), Deadline: tc.launch}) ||
			out.LaunchDeadline != nil || out.NextDecision != "inspect_current_owner_status" ||
			out.Builder.Source != "enrolled_profile" || out.Builder.RequestEvidence != "not_inspected" {
			t.Fatalf("retained launch advice at its deadline: %+v", out)
		}
	}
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
	native := clampNative{task: &task, config: lima.WorkerConfig{PublicTaskGateway: true, NativeProfileSHA256: lima.PublicTaskNativeProfileSHA256()},
		target: contracts.WorkerTarget{RunnerID: "native", BootID: "fixture"}}
	prepared := DeliveryPlanPreparation{Call: call, Request: contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: ref, Kind: contracts.KindPublicTaskCodex,
		IssuedAt: call.IssuedAt, Deadline: call.Deadline, RunnerID: native.target.RunnerID, BootID: native.target.BootID,
		OutputLimit: publicTaskOutputLimit, ProfileSHA256: native.config.NativeProfileSHA256, PolicySHA256: policy.Digest(),
		Prepared:   &contracts.PreparedProfile{ManifestSHA256: hash, SubjectRevision: testPreparedSubject, ConfigSHA256: testSolPreparedConfigSHA256},
		PublicTask: &contracts.PublicTaskInput{Task: task, Preimage: source},
	}}
	recipeSHA := native.config.Runner().ExpectedNativeRecipeSHA256()
	prepared.Facts = testPreRunFacts(t, prepared.Request, recipeSHA)
	if got, err := validatePreRunPreparation(native, call, ref, prepared); err != nil || got.Ref != ref || got.NativeModel() != contracts.CodexSmokeModel {
		t.Fatalf("could not inspect the prepared request before grant: %+v %v", got, err)
	}
	for name, substitute := range map[string]func(*DeliveryPlanPreparation){
		"grant already written":     func(v *DeliveryPlanPreparation) { v.PlanWritten = true },
		"wrong builder":             func(v *DeliveryPlanPreparation) { v.Request.Ref.Run.RunID = "foreign" },
		"changed stage":             func(v *DeliveryPlanPreparation) { v.Call.Deadline = v.Call.Deadline.Add(time.Second) },
		"changed output limit":      func(v *DeliveryPlanPreparation) { v.Request.OutputLimit++ },
		"wrong facts request":       func(v *DeliveryPlanPreparation) { v.Facts.Binding.RequestSHA256 = hash },
		"wrong facts launch":        func(v *DeliveryPlanPreparation) { v.Facts.Binding.Launch.Run.RunID = "other" },
		"wrong facts subject":       func(v *DeliveryPlanPreparation) { v.Facts.Binding.BaseRevision = "other" },
		"wrong facts deadline":      func(v *DeliveryPlanPreparation) { v.Facts.Deadline = v.Facts.Deadline.Add(time.Second) },
		"wrong facts effects":       func(v *DeliveryPlanPreparation) { v.Facts.Effect = policy.ReviewedGatewayEffect() },
		"missing facts observation": func(v *DeliveryPlanPreparation) { v.Facts.ObservedAt = time.Time{} },
		"missing facts context":     func(v *DeliveryPlanPreparation) { v.Facts.Binding.ContextSHA256 = "" },
		"missing facts harness":     func(v *DeliveryPlanPreparation) { v.Facts.Binding.HarnessSHA256 = "" },
		"missing facts recipe":      func(v *DeliveryPlanPreparation) { v.Facts.Binding.RecipeSHA256 = "" },
		"wrong pinned harness":      func(v *DeliveryPlanPreparation) { v.Facts.Binding.HarnessSHA256 = hash },
		"wrong route recipe":        func(v *DeliveryPlanPreparation) { v.Facts.Binding.RecipeSHA256 = hash },
		"unsupported subject": func(v *DeliveryPlanPreparation) {
			binding := *v.Request.Prepared
			binding.SubjectRevision = hash
			v.Request.Prepared = &binding
			v.Facts = testPreRunFacts(t, v.Request, recipeSHA)
		},
		"config for Luna": func(v *DeliveryPlanPreparation) {
			binding := *v.Request.Prepared
			binding.ConfigSHA256 = "7313133b932235e2579bfac625b56cac015d099c9435b5462dfc57ac3a068093"
			v.Request.Prepared = &binding
			v.Facts = testPreRunFacts(t, v.Request, recipeSHA)
		},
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

func testPreRunFacts(t *testing.T, req contracts.LaunchRequest, recipeSHA string) policy.Facts {
	t.Helper()
	invocation, err := req.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.SHA256([]byte("fixture facts"))
	return policy.Facts{SchemaVersion: policy.Version, ObservedAt: req.IssuedAt, Deadline: req.Deadline, OutputLimit: req.OutputLimit,
		Effect: policy.SyntheticGatewayEffect(),
		Binding: policy.Binding{Launch: req.Ref, Role: "builder", RequestSHA256: invocation.RequestDigest,
			RunnerID: req.RunnerID, BootID: req.BootID, BaseRevision: req.Prepared.SubjectRevision,
			ManifestSHA256: req.Prepared.ManifestSHA256, ContextSHA256: pin, HarnessSHA256: contracts.CodexSmokeSHA256, RecipeSHA256: recipeSHA}}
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
	projection, err := spend.ReviewedClampProjectionSHA256()
	if err != nil {
		t.Fatal(err)
	}
	sealedQuoteExpiry := req.Deadline.Add(3 * time.Minute)
	quote := spend.PendingEnrollment{Quote: &spend.ReviewedQuote{ProjectedRequestSHA256: projection, ExpiresAt: sealedQuoteExpiry},
		Worker: worker.DispatchBinding{StateRoot: cfg.Native.StateRoot, JournalSHA256: cfg.NativeTarget.JournalID, RequestSHA256: digest},
		Terms: spend.Grant{Launch: req.Ref, Model: req.NativeModel(), WorstCaseMicroUSD: 100,
			NotBefore: now.Add(-time.Minute), ExpiresAt: req.Deadline}}
	call := contracts.DeliveryCall{Deadline: req.Deadline}
	if err := validatePreRunSpendScope(quote, cfg, req.Ref, req.NativeModel(), call); err != nil {
		t.Fatal(err)
	}
	if err := validatePreRunSpendBinding(quote, req); err != nil {
		t.Fatal(err)
	}
	out := preRunSpend(base, quote, now)
	if out.State != "reviewed_one_call_quote" || out.OneCallCeiling == nil || *out.OneCallCeiling != 100 ||
		out.Balance != "not_inspected" || out.Authorization != "not_inspected" ||
		out.QuoteExpiresAt == nil || !out.QuoteExpiresAt.Equal(sealedQuoteExpiry) ||
		out.TermsExpiresAt == nil || !out.TermsExpiresAt.Equal(req.Deadline) {
		t.Fatalf("ceiling was lost or treated as balance or authority: %+v", out)
	}
	out = preRunSpend(base, quote, now.Add(2*time.Minute))
	if out.State != "quote_outside_window" || out.OneCallCeiling != nil ||
		out.QuoteExpiresAt == nil || !out.QuoteExpiresAt.Equal(sealedQuoteExpiry) {
		t.Fatalf("published an expired amount as current: %+v", out)
	}
	for name, substitute := range map[string]func(*spend.PendingEnrollment){
		"model":   func(v *spend.PendingEnrollment) { v.Terms.Model = contracts.PublicTaskLunaModel },
		"run":     func(v *spend.PendingEnrollment) { v.Terms.Launch.Run.RunID = "other" },
		"journal": func(v *spend.PendingEnrollment) { v.Worker.StateRoot += "-other" },
		"window":  func(v *spend.PendingEnrollment) { v.Terms.ExpiresAt = req.Deadline.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := quote
			substitute(&bad)
			expectCode(t, validatePreRunSpendScope(bad, cfg, req.Ref, req.NativeModel(), call), contracts.CodeConflict)
		})
	}
	for name, substitute := range map[string]func(*spend.PendingEnrollment){
		"request": func(v *spend.PendingEnrollment) { v.Worker.RequestSHA256 = contracts.SHA256([]byte("different")) },
		"projection": func(v *spend.PendingEnrollment) {
			q := *v.Quote
			q.ProjectedRequestSHA256 = contracts.SHA256([]byte("different clamp request"))
			v.Quote = &q
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := quote
			substitute(&bad)
			expectCode(t, validatePreRunSpendBinding(bad, req), contracts.CodeConflict)
		})
	}
}

func TestPreRunSpendRecomputesTheCompletePublicProjection(t *testing.T) {
	now := time.Now().UTC()
	const source = "print(0)\n"
	input := contracts.PublicTaskInput{Preimage: source, Task: contracts.PublicFileTask{
		SchemaVersion: contracts.Version, File: "minutes.py", Instructions: "Round up.",
		PreimageSHA256: contracts.SHA256([]byte(source)), CheckSHA256: contracts.SHA256([]byte("check")),
	}}
	for _, funded := range []bool{false, true} {
		input.FundedPublicTask = funded
		if funded {
			input.Model = contracts.PublicTaskLunaModel
		}
		req := contracts.LaunchRequest{Kind: contracts.KindPublicTaskCodex, PublicTask: &input, Deadline: now.Add(time.Minute)}
		digest, err := contracts.Digest(req)
		if err != nil {
			t.Fatal(err)
		}
		projection, err := spend.ReviewPublicTask(input)
		if err != nil {
			t.Fatal(err)
		}
		quote := spend.PendingEnrollment{Quote: &spend.ReviewedQuote{ProjectedRequestSHA256: projection.RequestSHA256},
			Worker: worker.DispatchBinding{RequestSHA256: digest},
			Terms:  spend.Grant{Model: req.NativeModel(), WorstCaseMicroUSD: 100, NotBefore: now.Add(-time.Minute), ExpiresAt: req.Deadline}}
		if funded {
			quote.FundedPublicTask = &spend.FundedPublicTask{Projection: projection}
		} else {
			quote.PublicTask = &projection
		}
		if err := validatePreRunSpendBinding(quote, req); err != nil {
			t.Fatalf("exact funded=%t projection refused: %v", funded, err)
		}
		quotedProjection := quote.Quote.ProjectedRequestSHA256
		quote.Quote.ProjectedRequestSHA256 = contracts.SHA256([]byte("another quote"))
		expectCode(t, validatePreRunSpendBinding(quote, req), contracts.CodeConflict)
		quote.Quote.ProjectedRequestSHA256 = quotedProjection
		if funded {
			quote.FundedPublicTask.Projection.RequestSHA256 = contracts.SHA256([]byte("another request"))
		} else {
			projection.RequestSHA256 = contracts.SHA256([]byte("another request"))
		}
		expectCode(t, validatePreRunSpendBinding(quote, req), contracts.CodeConflict)
	}
}
