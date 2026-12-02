package workflows

import (
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

func awaitDeliveryPlan(ctx workflow.Context, call contracts.DeliveryCall, cancelled func() bool) (string, error) {
	const interval = 5 * time.Second
	for !cancelled() {
		remaining := call.Deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			break
		}
		bound := min(remaining, interval)
		probe, stop := workflow.WithCancel(workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: bound, ScheduleToCloseTimeout: bound,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
		}))
		future := workflow.ExecuteActivity(probe, DeliveryActivity, contracts.DeliveryStep{
			Call: call, Action: contracts.DeliveryCheckPlan,
		})
		err := workflow.Await(ctx, func() bool { return cancelled() || future.IsReady() })
		if err != nil || cancelled() {
			stop()
			return "", err
		}
		var result contracts.DeliveryStageResult
		err = future.Get(probe, &result)
		stop()
		if err == nil && result.Outcome == contracts.DeliveryAccepted && call.CheckResult(result) == nil {
			return result.EvidenceSHA256, nil
		}
		if remaining := call.Deadline.Sub(workflow.Now(ctx)); remaining > 0 {
			if _, err := workflow.AwaitWithTimeout(ctx, min(remaining, interval), cancelled); err != nil {
				return "", err
			}
		}
	}
	return "", nil
}
