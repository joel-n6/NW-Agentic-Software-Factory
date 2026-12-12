package brokerpolicy

import (
	"context"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// lateRunner reports verified files only near the end of the time that the
// controller may hold the step lock.
type lateRunner struct {
	worker.Runner
	dispatch func()
	verified time.Time
}

func (r *lateRunner) Start(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	r.verified = time.Now().Add(worker.BrokerStartLimit - 300*time.Millisecond)
	r.dispatch()
	return r.Observe(ctx, in)
}

func (r *lateRunner) Observe(ctx context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	o, err := r.Runner.Observe(ctx, in)
	o.Native.FilesVerified = !time.Now().Before(r.verified)
	return o, err
}

func TestDispatchDuringStartWaitsForLateConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := testPolicy(t, 4)
		grant, bearer, body, launch := prepareGrant(t, 1, "late", nil)
		if err := p.ApprovePlan(t.Context(), []Grant{grant}); err != nil {
			t.Fatal(err)
		}
		authorized := make(chan error, 1)
		launch.Service.Runner = &lateRunner{Runner: launch.Service.Runner, dispatch: func() {
			go func() {
				_, err := p.Authorize(t.Context(), uint32(os.Geteuid()), bearer, body)
				authorized <- err
			}()
			synctest.Wait()
		}}
		launch.Start(t)
		if err := <-authorized; err != nil {
			t.Fatalf("broker refused an approved launch that its controller confirmed: %v", err)
		}
	})
}
