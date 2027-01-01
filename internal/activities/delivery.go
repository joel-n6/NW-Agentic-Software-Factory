package activities

import (
	"context"
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
)

// DeliveryRunner implements the fixed enrolled delivery steps. Start, Observe
// and Cancel receive the same immutable call. Observe must never create an effect.
type DeliveryRunner interface {
	Advance(context.Context, contracts.DeliveryStep) (contracts.DeliveryStageResult, error)
}

// ServiceHandoff is provided only by the enrolled controller. An accepted
// update by itself cannot authorize a bundle or the final evidence write.
type ServiceHandoff interface {
	CheckHandoff(context.Context, contracts.DeliveryStep) error
	WriteHandoff(context.Context, contracts.EvidenceDocument) (contracts.Artifact, error)
}

type Delivery struct {
	Handoff      ServiceHandoff
	Runner       DeliveryRunner
	Scope        contracts.Scope
	ConfigSHA256 string
	BaseRevision string
	File         string
	TaskSHA256   string
}

func (d Delivery) Advance(ctx context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
	call := step.Call
	if d.Runner == nil || call.Validate() != nil || d.Scope != call.Scope ||
		d.ConfigSHA256 != call.ConfigSHA256 || d.BaseRevision != call.BaseRevision ||
		d.File != call.File || d.TaskSHA256 != call.TaskSHA256 ||
		step.PlanSHA256 != "" && (!contracts.IsDigest(step.PlanSHA256) || step.Action != contracts.DeliveryStart ||
			call.Stage != contracts.DeliveryBuild || call.TaskSHA256 == "") {
		return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(
			"delivery step differs from enrolled route", contracts.CodeConflict, nil)
	}
	switch step.Action {
	case contracts.DeliveryCheckPlan:
		if call.Stage != contracts.DeliveryBuild || call.TaskSHA256 == "" {
			return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(
				"plan inspection requires a public-file build", contracts.CodeInvalid, nil)
		}
	case contracts.DeliveryStart, contracts.DeliveryObserve, contracts.DeliveryCancel:
	default:
		return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(
			"unsupported delivery action", contracts.CodeInvalid, nil)
	}
	if call.ServiceHandoff != nil {
		if d.Handoff == nil {
			return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(
				"service handoff requires the enrolled controller", contracts.CodeConflict, nil)
		}
		if err := d.Handoff.CheckHandoff(ctx, step); err != nil {
			var coded *contracts.Error
			if errors.As(err, &coded) && coded.Code == contracts.CodeHandoffDenied {
				return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(coded.Message, coded.Code, nil)
			}
			return contracts.DeliveryStageResult{}, err
		}
	}
	result, err := d.Runner.Advance(ctx, step)
	if err != nil {
		return contracts.DeliveryStageResult{}, err
	}
	if err := call.CheckResult(result); err != nil {
		return contracts.DeliveryStageResult{}, temporal.NewNonRetryableApplicationError(
			"delivery result differs from its exact stage", contracts.CodeConflict, nil)
	}
	return result, nil
}
