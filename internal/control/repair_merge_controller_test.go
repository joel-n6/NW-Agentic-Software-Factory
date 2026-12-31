package control

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Start from a journal produced by all three publication callbacks and gate.
func exerciseMergeHandoff(t *testing.T, j trialJournal, e contracts.Enrollment, p repairPublication, s repairCheckSession, live github.RepairReviewState, now time.Time) {
	t.Helper()
	ctx := t.Context()
	w := github.RepairReviewWindow{CI: s.CI, Ready: s.Ready, First: p.Pull.Head, Reserved: now, Marker: p.Draft.marker()}
	plan := github.RepairMergePlan{Window: w, Observed: live, Decision: s.Decision}
	prepares, controls, sends, reads := 0, 0, 0, 0
	prepare := func(context.Context) (github.RepairMergePlan, error) { prepares++; return plan, nil }
	valid := true
	guard := func(ctx context.Context) error {
		return j.verifyMergeRecords(ctx, e, p, plan, s.Reviewer, now, func(d providerconfig.ServiceDecision) bool {
			return valid && string(d.Signature) == "fixture" && d.Statement.Evidence == live.Proof
		})
	}
	if err := guard(ctx); err != nil {
		t.Fatal(err)
	}
	valid = false
	if guard(ctx) == nil {
		t.Fatal("revoked signature")
	}
	valid = true
	plan.Observed.Published[1].ID++
	if guard(ctx) == nil {
		t.Fatal("changed check ID")
	}
	plan.Observed = live
	intent, err := github.RepairMergeIntent(j.scope, s.CI.Pull)
	if err != nil {
		t.Fatal(err)
	}
	revision := contracts.SHA256([]byte("merge"))
	hold := errors.New("read interrupted")
	ops := repairMergeOps{
		now:   func() time.Time { return now },
		guard: guard,
		submit: func(_ context.Context, reserve func(github.TrialWriteIntent) error) (github.MergeAcknowledgment, github.AppScopeObservation, error) {
			if err := reserve(intent); err != nil {
				t.Fatal(err)
			}
			sends++
			return github.MergeAcknowledgment{Lost: true}, github.AppScopeObservation{SchemaVersion: contracts.Version, Installation: p.Draft.Publisher, Effect: "merge", Permission: "contents:write", Target: p.advanceTarget(s.CI.Pull.Head, e), ObservedAt: now, ExpiresAt: &e.ExpiresAt, State: "verified", MintStatus: "issued", RevocationStatus: "revoked"}, nil
		},
		read: func(_ context.Context, ack github.MergeAcknowledgment, from, until time.Time) (github.TrialMergeResult, error) {
			reads++
			if !ack.Lost || from != now || until != now {
				t.Fatal("wrong merge readback")
			}
			if reads == 1 {
				return github.TrialMergeResult{}, hold
			}
			return github.TrialMergeResult{Revision: revision, Reconciled: true}, nil
		}}
	paused := true
	perform := func(_ context.Context, pin string, before func() error, write func() (string, error)) error {
		controls++
		if paused {
			return hold
		}
		if pin != s.Decision || before() != nil {
			t.Fatal("unverified operator decision")
		}
		_, err := write()
		return err
	}
	selected, recovering, err := j.chooseRepairMerge(ctx, w, prepare)
	if err != nil || recovering {
		t.Fatal("fresh merge", err)
	}
	if _, err := j.completeRepairMerge(ctx, e, p, selected, false, ops, perform); !errors.Is(err, hold) || sends != 0 {
		t.Fatal("paused controller dispatched", err)
	}
	paused = false
	if _, err := j.completeRepairMerge(ctx, e, p, selected, false, ops, perform); !errors.Is(err, hold) || sends != 1 || reads != 1 {
		t.Fatal("expected interrupted readback", err)
	}
	changed := w
	changed.Ready.Event++
	if _, _, err := j.chooseRepairMerge(ctx, changed, prepare); err == nil {
		t.Fatal("other ready event")
	}
	selected, recovering, err = j.chooseRepairMerge(ctx, w, prepare)
	if err != nil || !recovering || prepares != 1 {
		t.Fatal("reopened reviews", err)
	}
	got, err := j.completeRepairMerge(ctx, e, p, selected, recovering, ops, perform)
	if err != nil || got != revision || controls != 2 || sends != 1 || reads != 2 {
		t.Fatal("unexpected replay", err, got, controls, sends, reads)
	}
	if err := os.Remove(j.path("security-receipt")); err != nil {
		t.Fatal(err)
	}
	if _, err := j.completeRepairMerge(ctx, e, p, selected, true, ops, perform); err == nil || reads != 2 {
		t.Fatal("ignored missing receipt")
	}
	if _, err := os.Stat(j.path("security-receipt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rebuilt missing receipt")
	}
}
