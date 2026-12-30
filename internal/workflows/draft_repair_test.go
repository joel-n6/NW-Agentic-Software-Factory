package workflows_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestDraftRepairPreservesOriginalAndReservesOneRemainingBuild(t *testing.T) {
	for _, tc := range []struct {
		name, terminalState           string
		spent, rejectBuild, delegated bool
	}{
		{name: "first build handed off"},
		{name: "preauthorized correction", delegated: true},
		{name: "delegated repair cannot restart after rejection", delegated: true, rejectBuild: true},
		{name: "local retry leaves no delegated attempt", delegated: true, spent: true},
		{name: "rejected correction consumes the final build", rejectBuild: true},
		{name: "both builds already used", spent: true},
		{name: "repair expires before dispatch", terminalState: "FAILED"},
		{name: "repair completion cannot be proved", terminalState: "UNKNOWN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spent := tc.spent
			env, in, store := deliveryTest(t)
			e, m := in.Enrollment, in.Manifest
			e.Delivery.File, e.Delivery.TaskSHA256 = "minutes.py", contracts.SHA256([]byte("exact public task"))
			var key ed25519.PrivateKey
			if tc.delegated {
				pub, priv, err := ed25519.GenerateKey(nil)
				if err != nil {
					t.Fatal(err)
				}
				key = priv
				e.Delivery.RepairGrant = contracts.DraftRepairGrant{
					Version: 1, Attempts: 2, ManifestSHA256: in.RequestDigest,
					Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "source", ID: 197},
					Issue:      66, CriteriaSHA256: contracts.SHA256([]byte("issue criteria")), SettingsRevision: contracts.SHA256([]byte("settings")),
					CorrectionSHA256: contracts.SHA256([]byte("Correct the reviewed boundary case.")),
					Check:            contracts.ReviewCheck{AppID: 773, Name: "Reviewed minutes behavior"},
					Service:          contracts.LocalReviewAuthority{Principal: "repair-service", PublicKey: base64.StdEncoding.EncodeToString(pub)}}
			}
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
			installed := contracts.SHA256([]byte("test installation"))
			env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: e.WorkflowID(), TaskQueue: e.PollQueue(installed)})
			if tc.terminalState != "" {
				env.RegisterWorkflowWithOptions(
					func(ctx workflow.Context, in contracts.FixtureInput) (contracts.DeliveryResult, error) {
						if in.DraftRepair != nil {
							if err := workflow.Sleep(ctx, 2*time.Minute); err != nil {
								return contracts.DeliveryResult{}, err
							}
							if tc.terminalState == "UNKNOWN" {
								return contracts.DeliveryResult{}, temporal.NewNonRetryableApplicationError(
									"no proof of when expiry occurred", contracts.CodeExpired, nil)
							}
						}
						return workflows.Delivery(ctx, in)
					}, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow, DisableAlreadyRegisteredCheck: true})
			}
			registerActivity(env, e.EvidenceRoot, store)
			firstPlan := contracts.SHA256([]byte("original plan"))
			secondPlan := contracts.SHA256([]byte("repair plan"))
			var originalBuilds, repairBuilds, repairActivities atomic.Int32
			var readyRepairPlan atomic.Bool
			env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
				call := step.Call
				if call.DraftRepair != nil {
					repairActivities.Add(1)
				}
				if err := call.Validate(); err != nil {
					t.Errorf("invalid delivered call: %v", err)
				}
				result := deliveryResult(call, contracts.DeliveryAccepted)
				if step.Action == contracts.DeliveryCheckPlan {
					if call.DraftRepair != nil {
						if !readyRepairPlan.Load() {
							return deliveryResult(call, contracts.DeliveryPending), nil
						}
						result.EvidenceSHA256 = secondPlan
						return result, nil
					}
					result.EvidenceSHA256 = firstPlan
					return result, nil
				}
				if call.Stage == contracts.DeliveryBuild {
					switch {
					case call.DraftRepair == nil:
						originalBuilds.Add(1)
						if step.PlanSHA256 != firstPlan {
							t.Error("original build lacked its plan")
						}
					default:
						repairBuilds.Add(1)
						if step.PlanSHA256 != secondPlan || call.Attempt != 2 || call.Candidate != "candidate-one" ||
							call.DraftRepair.Correction != "Correct the reviewed boundary case." {
							t.Errorf("repair dispatched without its exact candidate, budget, correction or plan: %+v", step)
						}
						if tc.rejectBuild {
							return deliveryResult(call, contracts.DeliveryRejected), nil
						}
					}
				}
				if spent && call.Stage == contracts.DeliveryVerify && call.Attempt == 1 {
					return deliveryResult(call, contracts.DeliveryRejected), nil
				}
				if result.Review != nil {
					result.Review.File = e.Delivery.File
					if call.DraftRepair != nil {
						result.Review.ParentRevision = call.DraftRepair.OriginalReview.CandidateRevision
					}
					result.Review.VerificationSHA256 = contracts.SHA256([]byte("accepted verification"))
					result.EvidenceSHA256, _ = contracts.Digest(*result.Review)
				}
				if call.Stage == contracts.DeliveryVerify {
					result.EvidenceSHA256 = contracts.SHA256([]byte("accepted verification"))
				}
				return result, nil
			}, activity.RegisterOptions{Name: workflows.DeliveryActivity})

			var submitted, first, concurrent, conflict, expired, retry, cascade updateResult
			var original contracts.Admission
			var proposal contracts.DraftRepairRequest
			decide := func(workflowID, id, action string) {
				t.Helper()
				var p contracts.DeliveryProgress
				value, err := env.QueryWorkflowByID(workflowID, workflows.DeliveryStatusQuery)
				if err != nil || value.Get(&p) != nil || p.State != "WAITING_DECISION" || p.Receipt == nil {
					t.Errorf("cannot decide against exact pending workflow %s: %+v %v", workflowID, p, err)
					return
				}
				if err := env.UpdateWorkflowByID(workflowID, workflows.DeliveryDecisionUpdate, id, &testsuite.TestUpdateCallback{
					OnReject: func(err error) { t.Errorf("decision rejected: %v", err) },
				}, deliveryDecision(id, action, p)); err != nil {
					t.Error(err)
				}
			}
			env.RegisterDelayedCallback(func() { update(env, "submit-original", m, &submitted) }, time.Second)
			env.RegisterDelayedCallback(func() {
				if spent {
					decide(m.WorkflowID(), "local-repair", contracts.DeliveryRepair)
				}
			}, 15*time.Second)
			env.RegisterDelayedCallback(func() {
				decide(m.WorkflowID(), "original-handoff", contracts.DeliveryApprove)
			}, 25*time.Second)
			env.RegisterDelayedCallback(func() {
				original = status(t, env, m)
				if original.State != "SUCCEEDED" || original.Artifact == nil || original.Delivery == nil ||
					original.Delivery.Receipt == nil || original.Delivery.Receipt.Review == nil {
					t.Errorf("original handoff missing: %+v", original)
					return
				}
				review := *original.Delivery.Receipt.Review
				feedback := contracts.DraftRepairFeedback{RepositoryID: "197", PullRequestID: "208", PullRequestNumber: "9",
					EvidenceID: "212", Kind: contracts.DraftRepairCheckFailure, HeadRevision: review.CandidateRevision,
					BaseRevision: review.BaseRevision, EvidenceSHA256: contracts.SHA256([]byte("attributed check failure")),
					PublicationSHA256: contracts.SHA256([]byte("approved draft publication"))}
				now := m.IssuedAt.Add(35 * time.Second)
				proposal = contracts.DraftRepairRequest{Manifest: m, Repair: contracts.DraftRepair{SchemaVersion: contracts.Version,
					OriginalRun: original.Run, OriginalRequestSHA256: original.RequestDigest, OriginalReview: review,
					HandoffEvidenceSHA256: original.Artifact.SHA256, Feedback: feedback,
					Correction: "Correct the reviewed boundary case.", AuthorizedAt: now.Add(-time.Second), Deadline: now.Add(time.Minute)}}
				sign := func(d *contracts.DraftRepair) {
					g := e.Delivery.RepairGrant
					d.Service = contracts.DraftRepairServiceDecision{Principal: g.Service.Principal, SettingsRevision: g.SettingsRevision, Check: g.Check}
					payload, err := d.ServiceSigningBytes(e)
					if err != nil {
						t.Fatal(err)
					}
					d.Service.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))
				}
				owner := proposal
				owner.Repair.OwnerUID = 42
				if tc.delegated {
					sign(&proposal.Repair)
					if !spent {
						checkServiceReservation(t, store, e, m, original, proposal.Repair, owner.Repair)
					}
				}
				stale := proposal
				stale.Repair.AuthorizedAt, stale.Repair.Deadline = now.Add(-2*time.Second), now.Add(-time.Second)
				if tc.delegated {
					sign(&stale.Repair)
				}
				updateDraftRepair(env, "expired", stale, &expired)
				updateDraftRepair(env, "first", proposal, &first)
				shifted := proposal
				shifted.Repair.Deadline = now.Add(time.Minute + time.Second)
				if tc.delegated {
					shifted = proposal
				}
				updateDraftRepair(env, "concurrent", shifted, &concurrent)
				changed := proposal
				changed.Repair.Correction = "A different requested change."
				if tc.delegated {
					changed = owner
				}
				updateDraftRepair(env, "conflicting", changed, &conflict)
			}, 35*time.Second)
			if !spent && tc.terminalState == "" {
				env.RegisterDelayedCallback(func() {
					if repairBuilds.Load() != 0 {
						t.Error("repair deployed before it received a new plan")
					}
					readyRepairPlan.Store(true)
				}, 46*time.Second)
				if !tc.rejectBuild {
					env.RegisterDelayedCallback(func() {
						decide(proposal.Repair.WorkflowID(), "repair-handoff", contracts.DeliveryApprove)
					}, 60*time.Second)
				}
			}
			if !spent {
				env.RegisterDelayedCallback(func() {
					updateDraftRepair(env, "lost-reply-retry", proposal, &retry)
					third := proposal
					third.Repair.OriginalRun.WorkflowID = proposal.Repair.WorkflowID()
					updateDraftRepair(env, "chain", third, &cascade)
				}, 180*time.Second)
			}
			env.ExecuteWorkflow(workflows.Admission, workflows.EnrollmentInput{
				Enrollment: e, NamespaceID: "fixture-namespace", InstallationID: installed,
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !submitted.called || submitted.err != nil {
				t.Fatalf("original never admitted: %+v", submitted)
			}
			finalOriginal := status(t, env, m)
			if finalOriginal.State != "SUCCEEDED" || finalOriginal.Run != original.Run || finalOriginal.DraftRepair != nil ||
				finalOriginal.Artifact == nil || *finalOriginal.Artifact != *original.Artifact {
				t.Fatalf("original handoff changed: %+v", finalOriginal)
			}
			var repair workflows.StatusResult
			value, err := env.QueryWorkflow(workflows.DraftRepairStatusQuery, m, original.Run)
			if err != nil || value.Get(&repair) != nil {
				t.Fatalf("draft repair query failed: %v", err)
			}
			if spent {
				verifyUpdateCode(t, first, contracts.CodeConflict)
				if repair.Error == nil || repair.Error.Code != contracts.CodeMissingLineage ||
					originalBuilds.Load() != 2 || repairBuilds.Load() != 0 {
					t.Fatalf("exhausted delivery was reopened: %+v", repair)
				}
				return
			}
			verifyUpdateCode(t, expired, contracts.CodeExpired)
			verifyUpdateCode(t, conflict, contracts.CodeConflict)
			verifyUpdateCode(t, cascade, contracts.CodeConflict)
			if tc.terminalState != "" {
				wantReason := "delivery ended without accepted stage proof"
				if tc.terminalState == "FAILED" {
					wantReason = "draft repair expired before child start"
				}
				a := repair.Admission
				if repair.Error != nil || a.Run.RunID == "" || a.State != tc.terminalState || a.Reason != wantReason ||
					a.Delivery != nil || a.Artifact != nil || repairActivities.Load() != 0 ||
					!retry.called || retry.err != nil || retry.admission.Run != a.Run || retry.admission.State != a.State {
					t.Fatalf("unexpected terminal repair or retry: repair=%+v retry=%+v activities=%d", a, retry, repairActivities.Load())
				}
				return
			}
			wantState := "SUCCEEDED"
			if tc.rejectBuild {
				wantState = "FAILED"
				d := repair.Admission.Delivery
				if d == nil || d.Call.Stage != contracts.DeliveryBuild || d.Receipt == nil ||
					d.Receipt.Outcome != contracts.DeliveryRejected || repair.Admission.Artifact != nil ||
					retry.admission.State != wantState {
					t.Fatalf("rejected build must remain terminal after a lost reply: %+v, retry %+v", repair, retry)
				}
			}
			if repair.Error != nil || repair.Admission.DraftRepair == nil || repair.Admission.Run == original.Run ||
				repair.Admission.State != wantState || repair.Admission.Delivery == nil || repair.Admission.Delivery.Call.Attempt != 2 ||
				originalBuilds.Load() != 1 || repairBuilds.Load() != 1 {
				t.Fatalf("wrong draft repair child outcome: %+v", repair)
			}
			for _, result := range []updateResult{first, concurrent, retry} {
				if !result.called || result.err != nil || result.admission.Run != repair.Admission.Run {
					t.Fatalf("same repair did not converge: %+v", result)
				}
			}
			var page workflows.AdmissionListResult
			value, err = env.QueryWorkflow(workflows.AdmissionListQuery, "")
			if err != nil || value.Get(&page) != nil || len(page.Items) != 1 || page.Items[0].Admission.Run != repair.Admission.Run {
				t.Fatalf("work list could not find successor: %+v, %v", page, err)
			}
		})
	}
}

func updateDraftRepair(env *testsuite.TestWorkflowEnvironment, id string, req contracts.DraftRepairRequest, result *updateResult) {
	env.UpdateWorkflow(workflows.DraftRepairUpdate, id, &testsuite.TestUpdateCallback{
		OnReject: func(err error) { result.called, result.err = true, err },
		OnComplete: func(value any, err error) {
			result.called, result.err = true, err
			if err == nil {
				result.admission = value.(contracts.Admission)
			}
		},
	}, req)
}

func checkServiceReservation(t *testing.T, store evidence.Store, e contracts.Enrollment, m contracts.Manifest, a contracts.Admission, service, owner contracts.DraftRepair) {
	t.Helper()
	ctx := t.Context()
	other := evidence.Store{Root: store.Root + "-owner"}
	if _, err := other.RecordDraftRepair(ctx, a, owner.OwnerUID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := other.RecordServiceDraftRepair(ctx, e, m, a, service); err == nil {
		t.Fatal("service displaced owner reservation")
	}
	fresh := service
	fresh.Service.Signature = ""
	fresh.AuthorizedAt = service.AuthorizedAt.Add(time.Second)
	fresh.Deadline = service.Deadline.Add(time.Second)
	for _, unavailable := range []evidence.Store{other, store} {
		if got, err := unavailable.ResumeServiceDraftRepair(ctx, e, m, a, fresh, fresh.AuthorizedAt); err == nil || got != (contracts.DraftRepair{}) {
			t.Fatal("recovered missing or owner-only decision")
		}
	}
	if _, err := store.RecordDraftRepair(ctx, a, 0, service); err == nil {
		t.Fatal("service recorded as owner")
	}
	for _, mutate := range []func(*contracts.DraftRepair){
		func(d *contracts.DraftRepair) { d.OwnerUID = 42 },
		func(d *contracts.DraftRepair) { d.Correction += " Changed." },
		func(d *contracts.DraftRepair) { d.Feedback.EvidenceID = "213" },
		func(d *contracts.DraftRepair) { d.Feedback.PullRequestID = "219" },
		func(d *contracts.DraftRepair) { d.Service.Check.AppID++ },
		func(d *contracts.DraftRepair) { d.Service.SettingsRevision = contracts.SHA256([]byte("different")) },
		func(d *contracts.DraftRepair) { d.Service.Signature += "x" },
		func(d *contracts.DraftRepair) { d.OwnerUID = 42 },
		func(d *contracts.DraftRepair) { d.Deadline = d.Deadline.Add(time.Second) },
	} {
		changed := service
		mutate(&changed)
		if _, err := store.RecordServiceDraftRepair(ctx, e, m, a, changed); err == nil {
			t.Fatal("changed proof reserved the attempt")
		}
	}
	for _, mutate := range []func(*contracts.DeliveryTarget){
		func(target *contracts.DeliveryTarget) { target.RepairGrant = contracts.DraftRepairGrant{} },
		func(target *contracts.DeliveryTarget) { target.RepairGrant.Issue++ },
		func(target *contracts.DeliveryTarget) { target.RepairGrant.Attempts++ },
		func(target *contracts.DeliveryTarget) { target.FundedPublicTask = true },
		func(target *contracts.DeliveryTarget) { target.ConfigSHA256 = contracts.SHA256([]byte("other config")) },
	} {
		target := *e.Delivery
		mutate(&target)
		changed := e
		changed.Delivery = &target
		if service.ValidateInput(changed, m, a.RequestDigest) == nil {
			t.Fatal("changed enrollment accepted")
		}
	}
	if got, err := store.RecordServiceDraftRepair(ctx, e, m, a, service); err != nil || got != service {
		t.Fatalf("reserve service repair: %v", err)
	}
	resumed := evidence.Store{Root: store.Root}
	if got, err := resumed.ResumeServiceDraftRepair(ctx, e, m, a, fresh, fresh.AuthorizedAt); err != nil || got != service {
		t.Fatalf("did not restore original signature and deadline: %v", err)
	}
	for _, scenario := range []string{"expired", "before observation", "changed publication", "different run", "changed correction", "already signed", "other enrollment"} {
		candidate, admission, when, enrollment := fresh, a, fresh.AuthorizedAt, e
		switch scenario {
		case "expired":
			when = service.Deadline
		case "before observation":
			when = service.AuthorizedAt
		case "changed publication":
			candidate.Feedback.PublicationSHA256 = contracts.SHA256([]byte("different"))
		case "different run":
			admission.Run.RunID = "other"
		case "changed correction":
			candidate.Correction += " extra"
		case "already signed":
			candidate = service
		case "other enrollment":
			enrollment.RepositoryPath = "/unrelated"
		}
		if got, err := resumed.ResumeServiceDraftRepair(ctx, enrollment, m, admission, candidate, when); err == nil || got != (contracts.DraftRepair{}) {
			t.Fatalf("allowed resumed repair: %s", scenario)
		}
	}
	if got, err := resumed.RecordServiceDraftRepair(ctx, e, m, a, service); err != nil || got != service {
		t.Fatalf("replay: %v", err)
	}
	if _, err := resumed.RecordDraftRepair(ctx, a, owner.OwnerUID, owner); err == nil {
		t.Fatal("owner displaced service reservation")
	}
}

func TestSupervisedRepairWireCompatibility(t *testing.T) {
	for field, value := range map[string]any{"repair_grant": contracts.DeliveryTarget{}, "service": contracts.DraftRepair{OwnerUID: 42}} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if _, ok := fields[field]; ok {
			t.Fatalf("legacy digest input gained %s", field)
		}
	}
}
