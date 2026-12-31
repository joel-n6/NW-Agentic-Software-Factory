package github

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkRepairMergeFixture(t *testing.T, a DelegatedTarget, p *probe, live RepairReviewState, marker string, complete bool) {
	t.Helper()
	pub := TrialPublisher{Target: a, Installation: a.Repair.Publisher, Guard: func(context.Context) error { return nil }}
	ci := DraftCI{Pull: a.Pull, ChecksSHA256: live.CI, PublicationSHA256: marker}
	m, err := pub.readyPlan(ci, marker, "PR_test")
	if err != nil {
		t.Fatal(err)
	}
	ready := live.Ready
	ready.Intent = m.Intent
	digest, err := a.Repair.StatementFor(live.Proof)
	if err != nil {
		t.Fatal(err)
	}
	w := RepairReviewWindow{CI: ci, Ready: ready, First: live.First, Marker: marker, Reserved: ready.At}
	plan := RepairMergePlan{Window: w, Decision: digest, Observed: live}
	check := func(plan RepairMergePlan) error { return pub.checkRepairMerge(t.Context(), p, plan) }
	if err := check(plan); (err == nil) != complete {
		t.Fatal("unexpected merge eligibility", err)
	}
	if !complete {
		return
	}
	for _, name := range []string{"original", "decision", "CI", "receipt", "request", "ready", "marker", "changed ID", "other service", "revoked"} {
		t.Run("merge "+name, func(t *testing.T) {
			changed := plan
			switch name {
			case "original":
				changed.Window.First = a.Pull.Base
			case "decision":
				changed.Decision = marker
			case "CI":
				changed.Window.CI.ChecksSHA256 = marker
			case "receipt":
				changed.Observed.Published[2] = Check{}
			case "request":
				changed.Window.Ready.SecurityRequest++
			case "ready":
				changed.Window.Ready.Event++
			case "marker":
				changed.Window.Marker = live.Proof
			case "changed ID":
				changed.Observed.Published[0].ID++
			case "other service":
				changed.Observed.References.Application++
			case "revoked":
				calls := 0
				pub.Guard = func(context.Context) error {
					calls++
					if calls == 2 {
						return errors.New("revoked")
					}
					return nil
				}
			}
			if check(changed) == nil {
				t.Fatal("allowed changed merge evidence")
			}
		})
	}
}

func TestRepairMergeDispatch(t *testing.T) {
	e, pr := inputs(t)
	id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}
	for _, name := range []string{"once", "reserved", "expired", "canceled", "changed", "paused", "lost response"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			hold := errors.New("held")
			reserved := name == "reserved"
			sent, reads := 0, 0
			expiry := time.Now().Add(time.Minute)
			if name == "expired" {
				expiry = time.Now()
			}
			pub := TrialPublisher{Target: DelegatedTarget{Pull: id}}
			want := fmt.Sprintf(`{"merge_method":"merge","sha":%q}`, headSHA)
			pub.Reserve = func(i TrialWriteIntent) error {
				if reserved {
					return hold
				}
				if i.Operation != "merge" || i.PullNumber != id.PullNumber || i.Head != id.Head || i.TrialWriteScope != pub.WriteScope() || i.RequestSHA256 != contracts.SHA256([]byte(want)) {
					t.Fatal("wrong intent")
				}
				reserved = true
				return nil
			}
			pub.Guard = func(context.Context) error {
				if name == "paused" && reads > 0 {
					return hold
				}
				return nil
			}
			verify := func(context.Context) error {
				if !reserved {
					t.Fatal("readback before reservation")
				}
				reads++
				if name == "changed" {
					return hold
				}
				if name == "canceled" {
					cancel()
				}
				return nil
			}
			send := func(body string) error {
				if reads != 1 || body != want {
					t.Fatal("unverified or wrong merge request")
				}
				sent++
				if name == "lost response" {
					return errMergeReplyLost
				}
				return nil
			}
			run := func() error {
				return pub.dispatchRepairMerge(ctx, RepairMergePlan{Window: RepairReviewWindow{CI: DraftCI{Pull: id}}}, expiry, verify, send)
			}
			err := run()
			if (err == nil) != (name == "once") || run() == nil {
				t.Fatal("unexpected result", err)
			}
			expected := 0
			if name == "once" || name == "lost response" {
				expected = 1
			}
			if sent != expected {
				t.Fatal("unexpected dispatch count", sent)
			}
		})
	}
}
