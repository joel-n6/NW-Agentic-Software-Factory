package control

import (
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func TestVersionedSocketDecision(t *testing.T) {
	r, b := decisionFixture(t, time.Now().Add(time.Hour))
	ctx := t.Context()
	uid := r.target.Operator
	q := operator.RunCommand{Target: b, Request: controlDigest("pause"), Action: "pause"}
	if _, err := r.handleCommand(ctx, uid+1, q); err == nil {
		t.Fatal("wrong operator")
	}
	initial, err := r.handleCommand(ctx, uid, operator.RunCommand{})
	if err != nil || initial.Sequence != 0 || initial.Target != b || initial.Pull != r.target.Pull {
		t.Fatal(initial, err)
	}
	paused, err := r.handleCommand(ctx, uid, q)
	if err != nil || paused.State != "paused" {
		t.Fatal(paused, err)
	}
	resume := operator.RunCommand{Target: b, Request: controlDigest("resume"), Action: "resume"}
	if _, err := r.handleCommand(ctx, uid, resume); err == nil {
		t.Fatal("stale resume")
	}
	resume.Sequence = paused.Sequence
	if v, err := r.handleCommand(ctx, uid, resume); err != nil || v.State != "running" {
		t.Fatal(v, err)
	}
	if v, err := r.handleCommand(ctx, uid, q); err != nil || v != paused {
		t.Fatal("lost receipt", v, err)
	}
	if v, err := r.handleCommand(ctx, uid, operator.RunCommand{}); err != nil || v.State != "running" || v.Sequence != 2 {
		t.Fatal(v, err)
	}
}
