package workflows_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

func TestPublicFilePlanWait(t *testing.T) {
	for _, tc := range []struct {
		name              string
		want              string
		late, cancel, old bool
	}{
		{name: "late plan, one uncertain start reconciled", want: "STOPPED", late: true},
		{name: "cancellation before plan", want: "STOPPED", cancel: true},
		{name: "deadline without a plan", want: "FAILED"},
		{name: "default-version existing cadence", want: "FAILED", old: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, in, _ := deliveryTest(t)
			in.Enrollment.Delivery.File = "minutes.py"
			in.Enrollment.Delivery.TaskSHA256 = contracts.SHA256([]byte("public file task"))
			in.Enrollment.TaskQueue = contracts.ExpectedDeliveryTaskQueue(in.Enrollment.EvidenceRoot, in.Enrollment.Scope, *in.Enrollment.Delivery)
			if tc.old {
				env.OnGetVersion(workflows.DeliveryPlanWaitChange, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			plan := contracts.SHA256([]byte("exact private plan"))
			var prepared atomic.Bool
			var checks, starts, observes atomic.Int32
			env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
				switch step.Action {
				case contracts.DeliveryCheckPlan:
					checks.Add(1)
					if prepared.Load() {
						result := deliveryResult(step.Call, contracts.DeliveryAccepted)
						result.EvidenceSHA256 = plan
						return result, nil
					}
					return deliveryResult(step.Call, contracts.DeliveryPending), nil
				case contracts.DeliveryStart:
					if step.Call.Stage != contracts.DeliveryBuild {
						t.Errorf("unexpected stage %s", step.Call.Stage)
					}
					starts.Add(1)
					if tc.old {
						if step.PlanSHA256 != "" {
							t.Error("legacy start changed its serialized dispatch")
						}
						return deliveryResult(step.Call, contracts.DeliveryRejected), nil
					}
					if step.PlanSHA256 != plan || !prepared.Load() {
						t.Error("effectful start lacked the exact current owner plan")
					}
					return contracts.DeliveryStageResult{}, temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)
				case contracts.DeliveryObserve, contracts.DeliveryCancel:
					observes.Add(1)
					if step.PlanSHA256 != "" {
						t.Error("a reconciliation was converted to a planned start")
					}
					if step.Action == contracts.DeliveryCancel {
						return deliveryResult(step.Call, contracts.DeliveryStopped), nil
					}
					return deliveryResult(step.Call, contracts.DeliveryPending), nil
				}
				t.Errorf("unexpected action %s", step.Action)
				return deliveryResult(step.Call, contracts.DeliveryRejected), nil
			}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
			signalCancel := func() {
				if err := env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryControlSignal,
					contracts.DeliveryControl{RequestSHA256: in.RequestDigest, Action: contracts.DeliveryCancel}); err != nil {
					t.Error(err)
				}
			}
			if !tc.old {
				env.RegisterDelayedCallback(func() {
					p := readDeliveryProgress(t, env, in)
					if p.State != contracts.DeliveryWaitingPlan || p.Receipt != nil || checks.Load() == 0 ||
						starts.Load() != 0 || observes.Load() != 0 {
						t.Errorf("owner delay occupied the dispatch path: %+v", p)
					}
					if tc.late {
						prepared.Store(true)
					}
					if tc.cancel {
						signalCancel()
					}
				}, 85*time.Second)
			}
			if tc.late {
				env.RegisterDelayedCallback(func() {
					p := readDeliveryProgress(t, env, in)
					if p.State != "UNKNOWN" || starts.Load() != 1 || observes.Load() == 0 {
						t.Errorf("uncertain launch recovered by more than one start: %+v; %d/%d", p, starts.Load(), observes.Load())
					}
					signalCancel()
				}, 115*time.Second)
			}
			env.ExecuteWorkflow(deliveryParent, in)
			out := deliveryOutcome(t, env)
			if out.Progress.State != tc.want || out.Progress.Receipt == nil || out.Evidence != nil {
				t.Fatalf("unexpected terminal outcome: %+v", out)
			}
			switch {
			case tc.old:
				if starts.Load() != 1 || checks.Load() != 0 {
					t.Fatal("old route added a plan check or changed its start")
				}
			case tc.late:
				if starts.Load() != 1 || observes.Load() == 0 {
					t.Fatal("late plan did not get exactly one start followed by reconciliation")
				}
			default:
				if starts.Load() != 0 || observes.Load() != 0 {
					t.Fatal("a cancelled or expired plan wait entered the worker journal path")
				}
			}
		})
	}
}

func TestFundedTaskStopsAfterOneRejectedCandidate(t *testing.T) {
	env, in, _ := deliveryTest(t)
	target := in.Enrollment.Delivery
	target.File = "units.py"
	target.TaskSHA256 = contracts.SHA256([]byte("funded public Python task"))
	target.FundedPublicTask = true
	in.Enrollment.TaskQueue = contracts.ExpectedDeliveryTaskQueue(in.Enrollment.EvidenceRoot, in.Enrollment.Scope, *target)
	var builds atomic.Int32
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		result := deliveryResult(step.Call, contracts.DeliveryAccepted)
		if step.Action == contracts.DeliveryCheckPlan {
			result.EvidenceSHA256 = contracts.SHA256([]byte("reviewed initial plan"))
			return result, nil
		}
		switch step.Call.Stage {
		case contracts.DeliveryBuild:
			builds.Add(1)
		case contracts.DeliveryCommit:
		case contracts.DeliveryVerify:
			return deliveryResult(step.Call, contracts.DeliveryRejected), nil
		default:
			t.Errorf("unexpected funded stage %q", step.Call.Stage)
		}
		return result, nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	p := out.Progress
	if builds.Load() != 1 || p.State != "FAILED" || p.Call.Stage != contracts.DeliveryVerify ||
		p.Call.Attempt != 1 || p.Receipt == nil || p.Receipt.Outcome != contracts.DeliveryRejected || out.Evidence != nil {
		t.Fatalf("rejected funded task advanced: %+v, starts=%d", out, builds.Load())
	}
}
