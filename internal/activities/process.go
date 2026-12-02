package activities

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
)

type ProcessSupervisor interface {
	Start(context.Context, contracts.LaunchRequest) (contracts.LaunchReceipt, error)
	Observe(context.Context, contracts.LaunchRef) (contracts.LaunchReceipt, error)
	Stop(context.Context, contracts.LaunchRef) (contracts.LaunchReceipt, error)
}

// ProcessFixture accepts one deterministic route registered independently by
// the operator. It allows neither a native harness nor task-supplied routing.
type ProcessFixture struct {
	Worker    ProcessSupervisor
	Target    *contracts.WorkerTarget
	Scope     contracts.Scope
	TaskQueue string
	JournalID func() (string, error)
}

func (p ProcessFixture) Start(ctx context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
	if err := p.check(call); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	return p.Worker.Start(ctx, call.Request)
}

func (p ProcessFixture) Observe(ctx context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
	if err := p.check(call); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	return p.Worker.Observe(ctx, call.Request.Ref)
}

func (p ProcessFixture) Stop(ctx context.Context, call contracts.ProcessCall) (contracts.LaunchReceipt, error) {
	if err := p.check(call); err != nil {
		return contracts.LaunchReceipt{}, err
	}
	return p.Worker.Stop(ctx, call.Request.Ref)
}

func (p ProcessFixture) check(call contracts.ProcessCall) error {
	r := call.Request
	if p.Worker == nil || p.Target == nil || p.JournalID == nil || *p.Target != call.Target ||
		p.Scope != r.Ref.Scope || p.TaskQueue != call.TaskQueue ||
		r.RunnerID != call.Target.RunnerID || r.BootID != call.Target.BootID ||
		r.Kind != contracts.KindFixture || r.ProfileSHA256 != "" ||
		r.Ref.StepID != contracts.ProcessStep || r.Ref.AttemptID != contracts.ProcessAttempt || r.Ref.LaunchID != contracts.ProcessLaunch ||
		r.OutputLimit != contracts.ProcessOutputLimit || r.Deadline.Sub(r.IssuedAt) != contracts.ProcessWindow ||
		call.Target.Validate() != nil || r.Validate() != nil {
		return temporal.NewNonRetryableApplicationError("process fixture route differs from registered enrollment", contracts.CodeConflict, nil)
	}
	journalID, err := p.JournalID()
	if err != nil || journalID != call.Target.JournalID {
		return temporal.NewNonRetryableApplicationError("private worker journal identity changed", contracts.CodeConflict, nil)
	}
	return nil
}
