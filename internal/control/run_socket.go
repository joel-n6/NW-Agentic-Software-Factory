package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func (r runControls) handleCommand(ctx context.Context, uid uint32, q operator.RunCommand) (operator.RunView, error) {
	var zero operator.RunView
	if !q.Valid() || uid != r.target.Operator {
		return zero, errRunHold
	}
	digest, err := contracts.Digest(r.target)
	if err != nil {
		return zero, errRunHold
	}
	var status runStatus
	if q == (operator.RunCommand{}) {
		status, err = r.change(ctx, nil)
	} else {
		status, err = r.decide(ctx, uid, q.Sequence, q.Target, q.Request, q.Action)
	}
	if err != nil {
		return zero, errRunHold
	}
	return operator.RunView{Target: digest, Sequence: status.Sequence, Pull: r.target.Pull, Expires: r.target.Expires, State: status.State, Pending: status.Pending != ""}, nil
}
